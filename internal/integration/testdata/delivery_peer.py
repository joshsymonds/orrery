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

def acknowledge_interrupt(request):
    print(json.dumps(dict(type="control_response", response=dict(
        subtype="success", request_id=request["request_id"], response=dict(cancelled=[])))), flush=True)

reject_further = False
count("launches")
for line in sys.stdin:
    request = json.loads(line)
    if request["type"] == "control_request" and request["request"]["subtype"] == "interrupt":
        acknowledge_interrupt(request)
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
            if "awaitInterrupt" in call:
                interrupt = json.loads(next(sys.stdin))
                if interrupt["request"]["subtype"] != "interrupt":
                    raise ValueError("expected an interrupt")
                acknowledge_interrupt(interrupt)
                send(type="result", subtype="error_during_execution", is_error=True, num_turns=1,
                     terminal_reason="aborted_streaming", errors=["interrupted"])
                break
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
