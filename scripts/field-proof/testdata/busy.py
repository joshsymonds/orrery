"""One active Claude turn. Leave later user messages queued until interrupted."""
import json
import os
import sys


def emit(**event):
    print(json.dumps(event), flush=True)


def record(event):
    with open(sys.argv[1], "a", encoding="utf-8") as log:
        print(json.dumps(dict(session=os.environ["VADA_SESSION"], cwd=os.getcwd(), event=event)), file=log)


args = sys.argv[2:]
record(dict(type="launch", model=args[args.index("--model") + 1] if "--model" in args else ""))
active = None
queued = []
for line in sys.stdin:
    packet = json.loads(line)
    if packet["type"] == "user":
        uid = packet["uuid"]
        if active is None:
            active = uid
            emit(type="system", subtype="init", session_id="busy", agents=[], tools=[])
            state = "started"
        else:
            queued.append(uid)
            state = "queued"
        emit(type="command_lifecycle", command_uuid=uid, state=state)
        record(packet)
    elif packet["type"] == "control_request" and packet["request"]["subtype"] == "interrupt":
        record(packet)
        for uid in queued:
            emit(type="command_lifecycle", command_uuid=uid, state="cancelled")
        emit(type="control_response", response=dict(subtype="success", request_id=packet["request_id"],
                                                   response=dict(cancelled=queued)))
        emit(type="command_lifecycle", command_uuid=active, state="completed")
        emit(type="result", subtype="success", session_id="busy", user_message_uuids=[active],
             is_error=False, num_turns=1, result="Stopped", usage={})
        active = None
        queued = []
