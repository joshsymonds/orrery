# An offline app-server. Each process records its handshake before answering.
import json
import os
from pathlib import Path
import sys

with open('launches', 'a') as log:
    print(json.dumps({
        'argv': sys.argv[1:],
        'home': os.environ['CODEX_HOME'],
        'session': os.environ['ORRERY_SESSION'],
        'leaked': [k for k in ('ANTHROPIC_API_KEY', 'OPENAI_API_KEY', 'TMUX', 'ORRERY_SUMMARIZER') if k in os.environ],
    }), file=log)

initialized = False
for line in sys.stdin:
    request = json.loads(line)
    method = request.get('method')
    with open('requests', 'a') as log:
        print(line, end='', file=log)
    if method == 'initialize':
        assert not initialized
        initialized = True
        result = {'userAgent': 'test-orrery', 'codexHome': os.environ['CODEX_HOME']}
    elif method == 'account/read':
        assert initialized and request['params'] == {'refreshToken': False}
        result = {'account': {'type': 'chatgpt', 'email': None, 'workspaceName': None, 'planType': 'unknown'},
                  'userId': 'offline-user', 'workspaceRouting': {'chatgptAccountId': 'offline-workspace'},
                  'requiresOpenaiAuth': True}
    elif method == 'initialized':
        continue
    elif method in ('thread/start', 'thread/resume'):
        params = request['params']
        if method == 'thread/resume':
            assert params['excludeTurns'] is True
        mode = {'read-only': 'readOnly', 'danger-full-access': 'dangerFullAccess'}[params['sandbox']]
        assert 'sandbox_mode=' + json.dumps(params['sandbox']) in sys.argv
        assert params['approvalPolicy'] == 'never' and 'approval_policy="never"' in sys.argv
        result = {'thread': {'id': params.get('threadId', 'example-thread'), 'turns': []},
                  'model': params['model'], 'cwd': str(Path.cwd()),
                  'sandbox': {'type': mode},
                  'approvalPolicy': params['approvalPolicy']}
    elif method == 'turn/start':
        def emit(method, **params):
            print(json.dumps({'method': method, 'params': dict(threadId='example-thread', **params)}), flush=True)
        turn = {'id': os.environ['ORRERY_SESSION'], 'status': 'inProgress'}
        print(json.dumps({'id': request['id'], 'result': {'turn': turn}}), flush=True)
        fixture = json.loads(Path('reports.json').read_text())
        for sample in fixture['reports']:
            emit('thread/tokenUsage/updated', turnId=turn['id'], tokenUsage={'total': sample})
        turn['status'] = fixture['end']
        if turn['status'] == 'completed':
            emit('item/completed', turnId=turn['id'], item={'type': 'agentMessage', 'phase': 'final_answer',
                 'id': 'message', 'text': '{"status":"ok"}'})
        emit('turn/completed', turn=turn)
        continue
    elif method == 'thread/items/list':
        params = request['params']
        assert params['threadId'] == 'example-thread' and params['limit'] > 0
        if 'cursor' not in params:
            result = {'data': [{'item': {'type': 'commandExecution', 'output': 'previous tool'}}],
                      'nextCursor': 'older'}
        else:
            assert params['cursor'] == 'older'
            result = {'data': [{'item': {'type': 'userMessage', 'clientId': 'carried'}}],
                      'nextCursor': None}
    elif method == 'mcpServerStatus/list':
        result = {'data': [{'name': 'orrery', 'tools': {'step_list': {'name': 'step_list'}}}]}
    else:
        raise AssertionError(method)
    print(json.dumps({'id': request['id'], 'result': result}), flush=True)
    if method == 'account/read':
        print(json.dumps({'method': 'account/rateLimits/updated',
                          'params': {'rateLimits': {'primary': {'usedPercent': 25}}}}), flush=True)
