"""A Claude stream peer. The Go test chooses each tool call and return."""
import contextlib
import json
import os
import socket
import subprocess
import sys

def option(name):
    return sys.argv[sys.argv.index(name) + 1]

def send(**fields):
    print(json.dumps(dict(session_id="session_1", user_message_uuids=answered, **fields)), flush=True)

def count(file):
    with open(os.path.join(os.path.dirname(sys.argv[1]), file), "a", encoding="utf-8") as log:
        print(os.environ.get("VADA_SESSION", "unattributed"), file=log)

def relay(procedure, payload):
    """Exercise the session relay directly, including requests outside the tool schema."""
    import http.client

    with contextlib.closing(http.client.HTTPConnection("localhost")) as client:
        client.sock = socket.socket(socket.AF_UNIX)
        client.sock.connect(os.path.join(os.path.dirname(os.environ["VADA_SOCKET"]), "sessions.sock"))
        client.request("POST", procedure, json.dumps(payload), {
            "Content-Type": "application/json", "Connect-Protocol-Version": "1",
            "Vada-Session": os.environ["VADA_SESSION"],
        })
        return client.getresponse().read().decode()

def together(config, calls, sessions, control):
    """Hold all three client requests inside the peer until each is in flight."""
    import concurrent.futures
    import select
    import tempfile
    import threading

    ready = threading.Barrier(len(calls))
    children = []
    sockets = []
    lock = threading.Lock()

    def launch(*args, **kwargs):
        with lock:
            if ready.broken:
                raise RuntimeError("batch cancelled")
            child = subprocess.Popen(*args, **kwargs)
            children.append(child)
            return child

    def forward():
        with listener.accept()[0] as client, socket.socket(socket.AF_UNIX) as upstream:
            with lock:
                if ready.broken:
                    return
                sockets.extend([client, upstream])
            prefix = b"POST /vada.engine.v1.Commands/RunCommand "
            if client.recv(len(prefix), socket.MSG_WAITALL) != prefix:
                raise RuntimeError("expected a submission")
            ready.wait()
            upstream.setblocking(False)
            upstream.connect(sessions)
            upstream.setblocking(True)
            upstream.sendall(prefix)
            peers = {client: upstream, upstream: client}
            while True:
                for source in select.select(list(peers), [], [])[0]:
                    data = source.recv(65536)
                    if not data:
                        return
                    peers[source].sendall(data)

    def submit(item):
        if "mcp" in item:
            with mcp({**config, "env": env}, launch) as send_tool:
                return send_tool(item)
        with launch([config["command"], "tool", item["tool"]], env=env, text=True,
                    stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT) as run:
            output, _ = run.communicate(json.dumps(item["input"]))
            return dict(code=run.returncode, output=output)

    with tempfile.TemporaryDirectory(dir=os.path.dirname(sys.argv[1])) as root, socket.socket(socket.AF_UNIX) as listener:
        listener.bind(os.path.join(root, "sessions.sock"))
        listener.listen()
        env = {**os.environ, **config.get("env", {}), "VADA_SOCKET": os.path.join(root, "vadad.sock")}
        # A client may finish without connecting. Watch completions alongside
        # the Go test's connection so its hang guard also cancels the batch.
        wake, stop = socket.socketpair()
        with wake, concurrent.futures.ThreadPoolExecutor(max_workers=2 * len(calls) + 1) as pool, stop:
            watch = pool.submit(select.select, [control, wake], [], [])
            submissions = [pool.submit(submit, item) for item in calls]
            tasks = submissions + [pool.submit(forward) for _ in calls]
            try:
                for count, task in enumerate(concurrent.futures.as_completed([watch, *tasks]), 1):
                    if task is watch:
                        raise RuntimeError("peer disconnected")
                    result = task.result()
                    if result and result["code"]:
                        return [result]
                    if count == len(tasks):
                        return [job.result() for job in submissions]
            except Exception as err:
                return [dict(code=1, output=str(err))]
            finally:
                with lock:
                    ready.abort()
                    listener.shutdown(socket.SHUT_RDWR)
                    for conn in sockets:
                        with contextlib.suppress(OSError):
                            conn.shutdown(socket.SHUT_RDWR)
                    for child in children:
                        child.kill()

@contextlib.contextmanager
def mcp(server, launch=subprocess.Popen):
    """Keep the session's advertised tools and connection for successive calls."""
    with launch([server["command"], *server.get("args", ["mcp"])], env={**os.environ, **server.get("env", {})},
                text=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as served:
        sequence = 0
        def request(method, params):
            nonlocal sequence
            sequence += 1
            print(json.dumps(dict(jsonrpc="2.0", id=sequence, method=method, params=params)), file=served.stdin, flush=True)
            for line in served.stdout:
                answer = json.loads(line)
                if answer.get("id") == sequence:
                    return answer
            raise RuntimeError("the MCP server ended early")

        request("initialize", dict(protocolVersion="2025-06-18", capabilities={}, clientInfo=dict(name="peer", version="1")))
        print(json.dumps(dict(jsonrpc="2.0", method="notifications/initialized")), file=served.stdin, flush=True)
        tools = request("tools/list", {})["result"]["tools"]

        def invoke(call):
            schema = next(t["inputSchema"] for t in tools if t["name"] == call["mcp"])
            for name, value in call["input"].items():
                offered = schema["properties"].get(name, {}).get("enum")
                if name not in schema["properties"] or offered and value not in offered:
                    return dict(code=1, output=f"{call['mcp']} does not offer {name}={value}")
            answer = request("tools/call", dict(name=call["mcp"], arguments=call["input"]))
            if "error" in answer:
                return dict(code=1, output=json.dumps(answer["error"]))
            result = answer["result"]
            return dict(code=int(result.get("isError", False)), output="".join(c["text"] for c in result["content"]))

        yield invoke


reject_further = False
count("launches")
for line in sys.stdin:
    request = json.loads(line)
    if request["type"] == "control_request" and request["request"]["subtype"] == "interrupt":
        print(json.dumps(dict(type="control_response", response=dict(
            subtype="success", request_id=request["request_id"], response=dict(cancelled=[])))), flush=True)
        continue
    if request["type"] != "user":
        continue
    count("turns")
    if reject_further:
        sys.exit(5)
    uid = request.get("uuid", "")
    answered = [uid]
    send(type="command_lifecycle", command_uuid=uid, state="started")
    config = (json.loads(option("--mcp-config"))["mcpServers"]["vada"]
              if "--mcp-config" in sys.argv else {"command": sys.argv[2]})
    send(type="system", subtype="init", agents=[option("--agent")] if "--agent" in sys.argv else [], tools=["StructuredOutput"])
    with socket.socket(socket.AF_UNIX) as sock, contextlib.ExitStack() as servers:
        invoke = None
        sock.connect(sys.argv[1])
        stream = sock.makefile("r")
        def reply(data):
            sock.sendall((json.dumps(data) + "\n").encode())
        reply(dict(session=os.environ["VADA_SESSION"], prompt=line, cwd=os.getcwd(),
                   schema=json.loads(option("--json-schema")) if "--json-schema" in sys.argv else None))
        for packet in stream:
            call = json.loads(packet)
            if "notice" in call:
                for follow in sys.stdin:
                    event = json.loads(follow)
                    if event["type"] == "user":
                        count("turns")
                        answered.append(event["uuid"])
                        send(type="command_lifecycle", command_uuid=event["uuid"], state="started")
                        reply(dict(code=0, output=follow))
                        break
                continue
            if "prose" in call or "return" in call:
                for message in answered:
                    send(type="command_lifecycle", command_uuid=message, state="completed")
            if "prose" in call:
                send(type="result", subtype="success", is_error=False, num_turns=1,
                     terminal_reason="completed", result=call["prose"], usage=call.get("usage", {}))
                break
            if "return" in call:
                reject_further = call.get("rejectFurther", False)
                send(type="result", subtype="success", is_error=False, num_turns=1,
                     terminal_reason="completed", result="reported", structured_output=call["return"], usage=call.get("usage", {}))
                break
            if "die" in call:
                sys.exit(3)
            if "relay" in call:
                reply(dict(code=0, output=relay(call["relay"], call["input"])))
                continue
            if "parallel" in call:
                results = together(config, call["parallel"], call["sessions"], sock)
                reply(dict(code=int(any(r["code"] for r in results)), output=json.dumps(results)))
                continue
            if "mcp" in call:
                if invoke is None:
                    invoke = servers.enter_context(mcp(config))
                reply(invoke(call))
                continue
            if "tool" in call:
                args = [config["command"], "tool", call["tool"]]
            else:
                args = call["argv"]
            effect = subprocess.run(args, input=json.dumps(call.get("input", {})), text=True,
                                    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=False)
            if call.get("lose"):
                sys.exit(3)
            reply(dict(code=effect.returncode, output=effect.stdout))
        else:
            sys.exit(4)
