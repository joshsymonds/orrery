"""Deterministic ACP and MSP peers for the real holder and adapter."""
import json
import os
import sys

muse = sys.argv[1] == "serve"
assert "OPENAI_API_KEY" not in os.environ
assert os.environ["HOME"].endswith("muse-home" if muse else "agy-home")
if muse:
    assert sys.argv[sys.argv.index("--contributor-mode")+1] == "off"

def send(**fields):
    print(json.dumps(dict(jsonrpc="2.0", **fields)), flush=True)

def update(method, **fields):
    send(method=method, params=dict(sessionId="thread", **fields))

for line in sys.stdin:
    req = json.loads(line)
    method, p = req["method"], req["params"]
    result = {}
    if method == "initialize":
        result = dict(grantedCapabilities=["sessionMcp"]) if muse else dict(protocolVersion=1)
    elif method == "initialized":
        continue
    elif method in ("session/new", "session/start", "session/resume"):
        if muse:
            server = p["config"]["mcpServers"]["orrery"]
            assert server["mode"] == "required"
            assert server["env"]["ORRERY_SESSION"] == "worker"
            result = dict(session=dict(sessionId="thread", providerId="meta", modelId="ember"))
        else:
            server = p["mcpServers"][0]
            assert server["env"][0]["value"] == "worker"
            result = dict(sessionId="thread", models=dict(currentModelId="other", availableModels=[dict(modelId="neon")]))
        assert server["args"][-2:] == ["mcp", "--step"]
    elif method == "session/set_model":
        assert p["modelId"] == "neon"
    elif method == "session/prompt":
        assert "schema" in p["prompt"][0]["text"]
        update("session/update", update=dict(sessionUpdate="agent_message_chunk", content=dict(text='{"status":"done"}')))
        result = dict(stopReason="end_turn", usage=dict(inputTokens=7, cachedReadTokens=3, outputTokens=2))
    elif method == "turn/start":
        send(id=req["id"], result=dict(turnId="t"))
        update("item/completed", item=dict(kind="agentMessage", itemId="a", turnId="t", text='{"status":"done"}'))
        update("session/tokenUsage", turnId="t", viewCursor="v1", usage=dict(inputTokens=10, cacheReadTokens=3, outputTokens=2))
        update("turn/foregroundCompleted", turnId="t")
        update("turn/completed", turnId="t", terminal="completed")
        continue
    else:
        raise ValueError(method)
    send(id=req["id"], result=result)
