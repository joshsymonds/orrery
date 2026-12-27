"""A Claude stream peer. The Go test chooses each tool call and return."""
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

def mcp(server, call):
    """Call one tool the way a provider does, over the session's own MCP server."""
    frames = [
        dict(jsonrpc="2.0", id=1, method="initialize", params=dict(
            protocolVersion="2025-06-18", capabilities={}, clientInfo=dict(name="peer", version="1"))),
        dict(jsonrpc="2.0", method="notifications/initialized"),
        dict(jsonrpc="2.0", id=2, method="tools/list"),
        dict(jsonrpc="2.0", id=3, method="tools/call", params=dict(name=call["mcp"], arguments=call["input"])),
    ]
    with subprocess.Popen([server["command"], *server.get("args", ["mcp"])], env={**os.environ, **server.get("env", {})},
                          text=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as served:
        replies = {}
        for frame in frames:
            print(json.dumps(frame), file=served.stdin, flush=True)
            while "id" in frame and frame["id"] not in replies:
                line = served.stdout.readline()
                if not line:
                    return dict(code=1, output="the MCP server ended early")
                answer = json.loads(line)
                replies[answer.get("id")] = answer
        served.stdin.close()
    schema = next(t["inputSchema"] for t in replies[2]["result"]["tools"] if t["name"] == call["mcp"])
    for name, value in call["input"].items():
        offered = schema["properties"].get(name, {}).get("enum")
        if name not in schema["properties"] or offered and value not in offered:
            return dict(code=1, output=f"{call['mcp']} does not offer {name}={value}")
    if "error" in replies[3]:
        return dict(code=1, output=json.dumps(replies[3]["error"]))
    result = replies[3]["result"]
    return dict(code=int(result.get("isError", False)), output="".join(c["text"] for c in result["content"]))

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
    with socket.socket(socket.AF_UNIX) as sock:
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
                import concurrent.futures
                import threading
                barrier = threading.Barrier(len(call["parallel"]))
                def submit(item):
                    barrier.wait()
                    if "mcp" in item:
                        return mcp(config, item)
                    run = subprocess.run([config["command"], "tool", item["tool"]],
                                         input=json.dumps(item["input"]), text=True,
                                         stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=False)
                    return dict(code=run.returncode, output=run.stdout)
                with concurrent.futures.ThreadPoolExecutor(max_workers=barrier.parties) as pool:
                    results = list(pool.map(submit, call["parallel"]))
                reply(dict(code=int(any(r["code"] for r in results)), output=json.dumps(results)))
                continue
            if "mcp" in call:
                reply(mcp(config, call))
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
