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
        print(os.environ.get("ORRERY_SESSION", "unattributed"), file=log)

def together(config, calls, sessions):
    """Hold all three client requests inside the peer until each is in flight."""
    import concurrent.futures
    import select
    import tempfile
    import threading

    ready = threading.Barrier(len(calls))
    def forward():
        with listener.accept()[0] as client, socket.socket(socket.AF_UNIX) as upstream:
            upstream.connect(sessions)
            prefix = b"POST /orrery.engine.v1.Delivery/Act "
            if client.recv(len(prefix), socket.MSG_WAITALL) != prefix:
                ready.abort()
                raise RuntimeError("expected a submission")
            ready.wait()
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
            with mcp({**config, "env": env}) as send_tool:
                return send_tool(item)
        run = subprocess.run([config["command"], "tool", item["tool"]], env=env,
                             input=json.dumps(item["input"]), text=True,
                             stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=False)
        return dict(code=run.returncode, output=run.stdout)

    with tempfile.TemporaryDirectory(dir=os.path.dirname(sys.argv[1])) as root, socket.socket(socket.AF_UNIX) as listener:
        listener.bind(os.path.join(root, "sessions.sock"))
        listener.listen()
        env = {**os.environ, **config.get("env", {}), "ORRERY_SOCKET": os.path.join(root, "orreryd.sock")}
        with concurrent.futures.ThreadPoolExecutor(max_workers=2 * len(calls)) as pool:
            relays = [pool.submit(forward) for _ in calls]
            results = list(pool.map(submit, calls))
            for relay in relays:
                relay.result()
            return results

@contextlib.contextmanager
def mcp(server):
    """Keep the session's advertised tools and connection for successive calls."""
    with subprocess.Popen([server["command"], *server.get("args", ["mcp"])], env={**os.environ, **server.get("env", {})},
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
    config = (json.loads(option("--mcp-config"))["mcpServers"]["orrery"]
              if "--mcp-config" in sys.argv else {"command": sys.argv[2]})
    send(type="system", subtype="init", agents=[option("--agent")] if "--agent" in sys.argv else [], tools=["StructuredOutput"])
    with socket.socket(socket.AF_UNIX) as sock, contextlib.ExitStack() as servers:
        invoke = None
        sock.connect(sys.argv[1])
        stream = sock.makefile("r")
        def reply(data):
            sock.sendall((json.dumps(data) + "\n").encode())
        reply(dict(session=os.environ["ORRERY_SESSION"], prompt=line, cwd=os.getcwd(),
                   schema=json.loads(option("--json-schema")) if "--json-schema" in sys.argv else None))
        for packet in stream:
            call = json.loads(packet)
            if "notice" in call:
                for follow in sys.stdin:
                    event = json.loads(follow)
                    if event["type"] == "user":
                        count("turns")
                        answered.append(event["uuid"])
                        reply(dict(code=0, output=follow))
                        break
                continue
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
            if "parallel" in call:
                results = together(config, call["parallel"], call["sessions"])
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
