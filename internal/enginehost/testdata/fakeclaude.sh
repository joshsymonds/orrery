#!/bin/sh
# fakeclaude.sh stands in for the claude binary in the engine host tests. It writes its pid to fakeclaude.pid in its
# working directory, then answers each user prompt with a scripted turn. The prompt number n counts from 1. A prompt
# containing ASK asks one AskUserQuestion, PERMIT asks for a Write permission, HANG streams text until an interrupt,
# FLOOD streams 50 finished text blocks, TRICKLE streams 60 finished text blocks one line each, as fakeclaude.pace
# releases them when it exists (see pace), TRICKLEHELD streams them as TRICKLE does but waits until fakeclaude.release
# exists in its directory before the last one, STALL streams the start of a text block and never finishes it, TERMPROOF
# ignores SIGQUIT and SIGTERM and then stalls as STALL does, HOLDQUIT ends its turn on the fakeclaude.turn FIFO and
# holds the stop's SIGQUIT until released through fakeclaude.quit, DIE streams the same start, writes fake died to stderr
# and exits with status 3, BACKGROUND starts a background shell task and ends
# its turn while the task runs, BGAGENT plays BACKGROUND with a background agent in place of the shell task, BGEND ends
# that task and then answers as any other prompt does, BGDONE answers with a
# success result whose structured output is done with no commit, and leaves any task listed, BGSELF starts two background
# agents and ends its turn with a not-done return, then, once fakeclaude.release exists, ends the first agent and starts a
# turn by itself, reading no stdin, which ends with a done return while the second agent still runs, LEFTOVER:PATH: starts
# a background shell task that holds the FIFO at PATH open for writing and never exits, as a Monitor's tail -f does, and
# ends its turn with a not-done return while the task runs, LEFTOVERHOLD:PATH: starts that task and then stays in a
# foreground Bash tool call that never ends (see leftover), BGSELFHELD plays BGSELF but
# holds the turn it starts by itself, after that turn's text block, until fakeclaude.open exists, BGSELFMID plays BGSELF's
# background task, but the turn claude starts by itself reads the next line from stdin during a Bash tool call and takes it
# in with the call's result (see bgselfmid), BGBASH and BGMONITOR start a background
# shell task through a Bash or a Monitor tool call and play BGSELF's release (see bgtool), PAIR answers with one
# assistant line that carries two finished text blocks, "fake pair n.1" and "fake pair n.2", SUBAGENT launches a
# subagent in the background and ends its turn, then, once fakeclaude.release exists, streams the subagent's content with
# no turn open and reads stdin again, SUBAGENTSELF plays SUBAGENT and then starts a turn by itself once fakeclaude.open
# exists, which runs until an interrupt (see subagent), TASKS makes an Agent tool call and starts a background agent
# for it and a background shell task, reports the agent's progress, first with its last tool and then with a summary,
# and ends the agent with a completed notification, then ends the turn while the shell task still runs, STEPDONE waits
# until fakeclaude.release exists in its directory, makes an empty commit there and ends with a success result whose
# structured output is that commit as done, READDONE waits as STEPDONE does and ends with a success result whose
# structured output is done with no commit, as a read-only step's return is, JUDGEHOLDS waits until fakeclaude.release exists in its directory and ends
# with a success result whose structured output holds the one assertion JUDGEHOLDS, FOLD waits until fakeclaude.release
# exists in its directory, then folds the next line it reads from stdin into its turn at a Bash tool result (see
# tool_fold): the turn streams one text block and ends with a success result that lists the uuids of both prompts as
# answered, WAITOPEN waits until fakeclaude.open
# exists in its directory before it opens its turn, then answers as any other prompt does, DAEMON starts a daemon with
# its stdio closed that it leaves running, as ssh leaves a ControlPersist master, which writes its pid to
# fakeclaude.daemon in its directory, and answers as any other prompt does once that pid is written, GRADLE runs
# $FAKE_GRADLE in its directory, as a build a tool call runs, and answers "fake gradle ok n" when it exits 0 and "fake
# gradle failed n" otherwise, LIMIT plays a usage-limit turn (a
# rejected seven_day rate_limit_event, an assistant line that carries the rate_limit error, then an error result, all
# saying "You've hit your limit"), LIMITNORESET plays that turn without the rate_limit_event, APIERROR plays an error
# turn with no structured return and ERRORRETURN an error turn whose structured output is a done return (see apierror
# and errorreturn), and any other prompt streams "fake reply n". The turns reproduce the stream lines captured from the
# real CLI, with only text, ids and the session id changed. Each turn lists in user_message_uuids the uuids of the prompts
# it answers: the uuid of the prompt that opened it, and for FOLD, MIDTURN and BGSELFMID the uuid of the folded message
# too, a turn claude starts by itself listing only the messages it folds. Every line it reads from stdin, prompts
# and answers alike, is appended to fakeclaude.stdin as it is read. It exits at stdin EOF.
# RELEASEDONE waits until fakeclaude.release exists in its directory, makes an empty commit there and ends with a success
# result whose structured output returns that commit as a release step's one commit, with its evidence. That evidence
# holds JUDGERELEASED, so a release judge's prompt, which carries the step's evidence, is answered as a judge.
# JUDGERELEASED waits as JUDGEHOLDS does and ends with a success result that releases the epic, with no uncovered
# postcondition.
# When fakeclaude.next exists in its directory as a prompt arrives, the contents of that file are matched in place of
# the prompt's text for that prompt, and the file is removed, so a test can choose what a later prompt, such as a
# resume, plays.
#
# REFUSED plays a turn Claude Code ends when it refuses the prompt as too long, with no work before it: an assistant
# message whose text is "Prompt is too long" and whose error is invalid_request, then an error result whose terminal
# reason is blocking_limit. REFUSEDPTL plays it with prompt_too_long as the terminal reason, and TOOLREFUSED makes a
# Bash tool call and takes its result in first, then plays REFUSED, so the session has done work (see refused and
# toolrefused).
#
# BGHANG starts a background task, streams a text block and holds its turn open until an interrupt, as HANG does,
# reading stdin while the turn runs (see bghang). The task stays listed for the whole turn, so a turn runs with a task
# listed.
#
# MIDTURN opens a turn with a Bash tool call, reads the next line from stdin while the turn runs, then ends the tool
# call with its result, which takes that line in, and streams one text block (see tool_fold).
#
# Each user line that carries a uuid gets command_lifecycle lines as Claude Code writes them: queued as it is read, and
# started as its turn opens. A WAITOPEN prompt is the exception: it is queued once fakeclaude.open exists, since it
# writes nothing until then. A line read while a turn runs stays queued until that turn's next tool result takes it in:
# it is started there and listed in the turn's user_message_uuids. A turn that ends normally writes completed for each
# uuid it answers, just before its result. A cancel_async_message request cancels a queued line, writing cancelled
# before {"cancelled":true}; for any other line it answers {"cancelled":false} and writes nothing. An interrupt with
# cancel_queued cancels every queued line, answers with the list, ends the turn with its error result, then cancels the
# opening line. A plain interrupt writes no lifecycle line. An interrupt with cancel_queued that is read while no turn runs
# answers with an empty list, {"still_queued":[],"cancelled":[]}, and writes nothing else; a plain one writes nothing.
# DIEQUEUED streams a text block and reads the next line from stdin while its turn runs, which queues that line. It then
# exits with status 0 without starting the line, so the process ends on its own with the line still queued (diequeued).
# DISCARDQUEUED does the same, but first reports the queued line discarded, as Claude does when it drops a queued line
# (discardqueued).
#
# Its init line lists the --agent it was given, or nothing when it was given none. A prompt that contains NOAGENT gets an
# init line that lists nothing, as a claude that did not load the agent would.
#
# Its init line also lists the tools it runs under, as Claude Code does. When the --agents JSON defines the --agent with a
# tools array, the init line lists exactly those tools. Otherwise it lists a full tool set that holds StructuredOutput. A
# turn returns structured_output only when StructuredOutput is among the listed tools, so an agent whose tools omit it
# returns no structured output, as Claude Code's agent does.

# assistant_line CONTENT [ERROR]: the assistant line that carries CONTENT, the JSON of its finished content blocks. It
# carries the error field ERROR when ERROR is given.
assistant_line() {
	error_field=
	if [ -n "$2" ]; then
		error_field='"error":"'"$2"'",'
	fi
	printf '%s\n' '{"type":"assistant","message":{"model":"claude-haiku-5-5","id":"msg_1","type":"message","role":"assistant","content":['"$1"'],"container":null,"stop_reason":null,"stop_sequence":null,"stop_details":null,"usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens":0,"service_tier":"redacted","inference_geo":"redacted","speed":"redacted"},"input_transformations":[],"diagnostics":null,"context_management":null},"parent_tool_use_id":'"$parent"','"$error_field"'"session_id":"session_1","uuid":"uuid_9","timestamp":"redacted","request_id":"req_2","user_message_uuid":"uuid_1","user_message_uuids":'"$answered"'}'
}

# text_block INDEX FULL DELTA...: a text block that streams each DELTA, then finishes as FULL.
text_block() {
	index=$1
	full=$2
	shift 2
	printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_start","index":'"$index"',"content_block":{"type":"text","text":""}},"session_id":"session_1","parent_tool_use_id":'"$parent"',"uuid":"uuid_7","api_message_id":"redacted"}'
	for delta in "$@"; do
		printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","index":'"$index"',"delta":{"type":"text_delta","text":"'"$delta"'"}},"session_id":"session_1","parent_tool_use_id":'"$parent"',"uuid":"uuid_8","api_message_id":"redacted"}'
	done
	assistant_line '{"type":"text","text":"'"$full"'"}'
	printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_stop","index":'"$index"'},"session_id":"session_1","parent_tool_use_id":'"$parent"',"uuid":"uuid_10","api_message_id":"redacted"}'
}

# line_uuid sets line_uuid to the uuid of the user message in line, or to nothing when line has none. A session writes the
# uuid as the message's last field, so it is read back from the line's end: a match from the front would cost time that
# grows with the square of the line's length, and a long prompt would stall the turn.
line_uuid() {
	line_uuid=
	case $line in
		*'"uuid":"'*'"}')
			line_uuid=${line%'"}'}
			line_uuid=${line_uuid##*'"'}
			;;
	esac
}

# next reads one stdin line into line, appends it to fakeclaude.stdin as read, and fails at EOF.
next() {
	IFS= read -r line || return 1
	printf '%s\n' "$line" >> fakeclaude.stdin
}

# next_turn reads one stdin line while a turn runs, as next does. A user line that carries a uuid is queued: its queued
# line is written now, and it waits in queue until the turn's next tool result takes it in. A cancel_async_message
# request is answered by cancel_async.
next_turn() {
	next || return 1
	case $line in
		*'"type":"user"'*)
			line_uuid
			if [ -n "$line_uuid" ]; then
				lifecycle "$line_uuid" queued
				queue="$queue $line_uuid"
			fi
			;;
		*'"cancel_async_message"'*) cancel_async ;;
	esac
}

# lifecycle UUID STATE: the command_lifecycle line that reports STATE for the prompt under UUID.
lifecycle() {
	printf '%s\n' '{"type":"command_lifecycle","command_uuid":"'"$1"'","state":"'"$2"'","session_id":"session_1"}'
}

# take_in takes in the queued lines, in the order they were read: each is started, and the turn lists it as answered.
# A turn that a prompt opened has that prompt's uuid in answered already. A turn claude started by itself has none, so
# its answered list holds only the lines taken in.
take_in() {
	for u in $queue; do
		lifecycle "$u" started
		answers="$answers $u"
		case $answered in
			'[]') answered='["'"$u"'"]' ;;
			*)
				answered=${answered%\]}
				answered="$answered,\"$u\"]"
				;;
		esac
	done
	queue=
}

# cancel_async answers the cancel_async_message request in line. A message still queued is cancelled, its cancelled
# lifecycle line written first, and never started. Any other message is not cancelled, and writes no lifecycle line.
cancel_async() {
	message=${line#*'"message_uuid":"'}
	message=${message%%'"'*}
	cancelled=false
	kept=
	for u in $queue; do
		if [ "$u" = "$message" ]; then
			cancelled=true
			lifecycle "$u" cancelled
		else
			kept="$kept $u"
		fi
	done
	queue=$kept
	control_success '{"cancelled":'"$cancelled"'}'
}

# cancel_queued cancels every queued line, in the order it was read, and answers the interrupt in line with the list.
cancel_queued() {
	cancelled_list=
	sep=
	for u in $queue; do
		lifecycle "$u" cancelled
		cancelled_list="$cancelled_list$sep\"$u\""
		sep=,
	done
	queue=
	control_success '{"still_queued":[],"cancelled":['"$cancelled_list"']}'
}

# control_success PAYLOAD: the success control_response to the request in line, holding PAYLOAD as its response.
control_success() {
	request_id=${line#*'"request_id":"'}
	request_id=${request_id%%'"'*}
	printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"'"$request_id"'","response":'"$1"'}}'
}

# turn_open starts a turn: the system init, the status and the message start. The init lists $agent, or nothing when
# omit_agent is set for the prompt that opened the turn, and lists the tools in $tools. The prompt that opened the turn
# is the first of the uuids in answers, and it is started as the turn opens.
turn_open() {
	opening=${answers# }
	opening=${opening%% *}
	if [ -n "$opening" ]; then
		lifecycle "$opening" started
	fi
	agents='[]'
	if [ -n "$agent" ] && [ -z "$omit_agent" ]; then
		agents='["'"$agent"'"]'
	fi
	printf '%s\n' '{"type":"system","subtype":"init","cwd":"redacted","session_id":"session_1","tools":['"$tools"'],"mcp_servers":[],"model":"claude-haiku-5-5","permissionMode":"default","slash_commands":["redacted"],"terminal_slash_commands":["redacted"],"apiKeySource":"redacted","claude_code_version":"2.1.321","output_style":"redacted","agents":'"$agents"',"skills":["redacted"],"plugins":[{"name":"redacted","path":"redacted","source":"redacted"}],"capabilities":["redacted"],"analytics_disabled":false,"product_feedback_disabled":false,"uuid":"uuid_4","memory_paths":{"auto":"redacted"},"original_cwd":"redacted","additional_directories":[],"messaging_socket_path":"redacted","fast_mode_state":"redacted","fast_mode_disabled_reason":"redacted","per_turn_effort_active":false,"ultrathink_available":false,"ultrathink_typed_raises":false,"view_mode":"redacted","user_message_uuids":'"$answered"'}'
	printf '%s\n' '{"type":"system","subtype":"status","status":"requesting","session_id":"session_1","uuid":"uuid_5","user_message_uuids":'"$answered"'}'
	printf '%s\n' '{"type":"stream_event","event":{"type":"message_start","message":{"model":"claude-haiku-5-5","id":"msg_1","type":"message","role":"assistant","content":[],"container":null,"stop_reason":null,"stop_sequence":null,"stop_details":null,"usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens":0,"service_tier":"redacted","inference_geo":"redacted","speed":"redacted"},"input_transformations":[],"diagnostics":null,"context_management":null}},"session_id":"session_1","parent_tool_use_id":null,"uuid":"uuid_6","ttft_ms":0,"thinking_display":"redacted","api_message_id":"redacted","user_message_uuid":"uuid_1","user_message_uuids":'"$answered"'}'
}

# turn_close ends a completed turn: the message delta, the message stop, a completed line for each uuid in answers and
# the success result. The result carries structured_output set to the JSON in structured when structured is set and
# structured_tool is set, which it is only when StructuredOutput is among the listed tools, and origin set to the JSON
# in origin when origin is set. Its result_index is result_index, 0 by default. Its is_error and result come from the
# variables is_error and result_text, which each prompt sets to false and redacted by default, and its terminal_reason
# from the variable terminal_reason, which each prompt sets to completed by default.
turn_close() {
	printf '%s\n' '{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null,"stop_details":null,"container":null},"usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0,"output_tokens_details":{"thinking_tokens":0},"iterations":[{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"type":"redacted"}]},"context_management":{"applied_edits":[]}},"session_id":"session_1","parent_tool_use_id":null,"uuid":"uuid_11","api_message_id":"redacted"}'
	printf '%s\n' '{"type":"stream_event","event":{"type":"message_stop"},"session_id":"session_1","parent_tool_use_id":null,"uuid":"uuid_12","api_message_id":"redacted"}'
	for u in $answers; do
		lifecycle "$u" completed
	done
	printf '%s' '{'
	if [ -n "$structured" ] && [ -n "$structured_tool" ]; then
		printf '%s' '"structured_output":'"$structured"','
	fi
	if [ -n "$origin" ]; then
		printf '%s' '"origin":'"$origin"','
	fi
	printf '%s\n' '"duration_api_ms":0,"stop_reason":"end_turn","session_id":"session_1","total_cost_usd":0,"usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0,"output_tokens_details":{"thinking_tokens":0},"server_tool_use":{"web_search_requests":0,"web_fetch_requests":0},"service_tier":"redacted","cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":0},"inference_geo":"redacted","iterations":[{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"type":"redacted"}],"speed":"redacted","fallback_credit":null},"modelUsage":{"key_1":{"inputTokens":0,"outputTokens":0,"cacheReadInputTokens":0,"cacheCreationInputTokens":0,"webSearchRequests":0,"costUSD":0,"contextWindow":0,"maxOutputTokens":0,"thinkingTokens":0,"cacheCreationEphemeral5mInputTokens":0,"cacheCreationEphemeral1hInputTokens":0,"canonicalModel":"redacted","provider":"redacted","costBasis":"redacted"}},"permission_denials":[],"terminal_reason":"'"$terminal_reason"'","fast_mode_state":"redacted","fast_mode_disabled_reason":"redacted","subagent_stats":{"spawned":0,"requested":{"background":0,"foreground":0,"unset":0},"started_in_background":0,"max_depth":0,"spawned_by_subagents":0,"completed":0,"failed":0,"killed":{"parent":0,"user":0,"system":0},"refused":{"depth_limit":0,"concurrency_limit":0,"budget":0},"by_type":{}},"safety_stops":0,"is_error":'"$is_error"',"num_turns":1,"subtype":"success","api_error_status":null,"result":"'"$result_text"'","ttft_ms":0,"type":"result","duration_ms":0,"uuid":"uuid_13","ttft_stream_ms":0,"time_to_request_ms":0,"first_content_frame_ms":0,"user_message_uuid":"uuid_1","user_message_uuids":'"$answered"',"request_sent_wall_ms":0,"first_request_input_tokens":0,"first_request_cache_read_input_tokens":0,"queued_turn_count":0,"result_index":'"$result_index"',"model_usage_since_last_result":{"key_1":{"inputTokens":0,"outputTokens":0,"cacheReadInputTokens":0,"cacheCreationInputTokens":0,"webSearchRequests":0,"costUSD":0,"contextWindow":0,"maxOutputTokens":0,"thinkingTokens":0,"cacheCreationEphemeral5mInputTokens":0,"cacheCreationEphemeral1hInputTokens":0,"canonicalModel":"redacted","provider":"redacted","costBasis":"redacted"}}}'
}

# reply streams "fake reply n" in two deltas and ends the turn.
reply() {
	# Pad the next protocol line past the first holder segment to exercise replay after rotation.
	case $prompt in
		*ROTATESPOOL*) printf '%4194304s' '' ;;
	esac
	turn_open
	text_block 0 "fake reply $n" "fake " "reply $n"
	turn_close
}

# limit plays a usage-limit turn. It sends a rejected seven_day rate_limit_event first, unless $1 is noreset, then an
# assistant line that carries the rate_limit error and the limit text, then an error result with that text.
limit() {
	turn_open
	if [ "$1" != noreset ]; then
		printf '%s\n' '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"seven_day","resetsAt":1900000000},"session_id":"session_1","uuid":"uuid_t3"}'
	fi
	assistant_line '{"type":"text","text":"You'\''ve hit your limit"}' rate_limit
	is_error=true
	result_text="You've hit your limit"
	turn_close
}

# apierror plays an error turn with no structured return, as an API error ends a turn: it streams one text block, then
# ends the turn with a success result that is_error sets, whose terminal reason is api_error and whose result text is
# "API Error: APIERROR fake overloaded". The result text names the mode, so a send-back that quotes the failed check
# plays the mode again.
apierror() {
	turn_open
	text_block 0 "fake api error $n" "fake api error $n"
	is_error=true
	terminal_reason=api_error
	result_text="API Error: APIERROR fake overloaded"
	turn_close
}

# refused plays a turn Claude Code ends when it refuses the prompt as too long, with no work before it (see
# refusal_end).
refused() {
	turn_open
	refusal_end "$1"
}

# refusal_end writes the assistant message Claude Code writes for a refused prompt, whose text is "Prompt is too long"
# and whose error is invalid_request, then ends the turn with an error result whose terminal reason is $1.
refusal_end() {
	assistant_line '{"type":"text","text":"Prompt is too long"}' invalid_request
	is_error=true
	terminal_reason=$1
	result_text="Prompt is too long"
	turn_close
}

# toolrefused makes a Bash tool call and takes its result in, as tool_fold does, then plays a refused turn (see
# refused).
toolrefused() {
	turn_open
	assistant_line '{"type":"tool_use","id":"toolu_refused_'"$n"'","name":"Bash","input":{"command":"fake"}}'
	printf '%s\n' '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"fake refused '"$n"'","tool_use_id":"toolu_refused_'"$n"'"}]},"parent_tool_use_id":null,"session_id":"session_1","uuid":"uuid_27","timestamp":"redacted"}'
	refusal_end blocking_limit
}

# errorreturn plays an error turn that carries a return: it streams one text block, then ends the turn with a success
# result that is_error sets, whose terminal reason is max_turns and whose structured output is a done return with no
# commit, as readdone's is.
errorreturn() {
	turn_open
	text_block 0 "fake error return $n" "fake error return $n"
	is_error=true
	terminal_reason=max_turns
	result_text="fake error return"
	structured='{"status":"done","summary":"fake done"}'
	turn_close
}

# ask sends an AskUserQuestion request, waits for the host's answer, then reports it.
ask() {
	turn_open
	printf '%s\n' '{"type":"control_request","request_id":"ask-'"$n"'","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","display_name":"AskUserQuestion","input":{"questions":[{"question":"Which color?","header":"Color","options":[{"label":"red","description":"red"},{"label":"blue","description":"blue"}],"multiSelect":false}]},"tool_use_id":"toolu_ask_'"$n"'","requires_user_interaction":true}}'
	next_turn
	printf '%s\n' '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"Which color? red","tool_use_id":"toolu_ask_'"$n"'"}]},"parent_tool_use_id":null,"session_id":"session_1","uuid":"uuid_26","timestamp":"redacted","tool_use_result":{"questions":[{"question":"Which color?","header":"Color","options":[{"label":"red","description":"red"},{"label":"blue","description":"blue"}],"multiSelect":false}],"answers":{"Which color?":"red"}},"tool_result_meta":[{"id":"redacted","permission_decision":{"decision":"allow","source":"redacted"}}]}'
	take_in
	text_block 0 "fake answered $n" "fake answered $n"
	turn_close
}

# permit sends a Write permission request, waits for the host's decision, then reports it.
permit() {
	turn_open
	printf '%s\n' '{"type":"control_request","request_id":"permit-'"$n"'","request":{"subtype":"can_use_tool","tool_name":"Write","display_name":"Write","input":{"file_path":"fake.txt","content":"fake"},"description":"write fake.txt","permission_suggestions":[{"type":"setMode","mode":"acceptEdits","destination":"session"}],"tool_use_id":"toolu_permit_'"$n"'"}}'
	next_turn
	case $line in
		*'"behavior":"allow"'*) text_block 0 "fake allowed $n" "fake allowed $n" ;;
		*) text_block 0 "fake denied $n" "fake denied $n" ;;
	esac
	turn_close
}

# hang streams text, then waits until an interrupt ends the turn with an error result.
hang() {
	turn_open
	text_block 0 "fake hanging $n" "fake hanging $n"
	await_interrupt
}

# await_interrupt reads stdin until an interrupt, then ends the open turn with the error result an interrupt gives. An
# interrupt with cancel_queued cancels the queued lines before that result, and the opening line after it.
await_interrupt() {
	cancel=
	while next_turn; do
		case $line in
			*'"subtype":"interrupt"'*)
				case $line in
					*'"cancel_queued":true'*) cancel=1 ;;
				esac
				break
				;;
		esac
	done
	if [ -n "$cancel" ]; then
		cancel_queued
	fi
	printf '%s\n' '{"duration_api_ms":0,"stop_reason":null,"session_id":"session_1","total_cost_usd":0,"usage":{"output_tokens_details":{"thinking_tokens":0},"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0,"server_tool_use":{"web_search_requests":0,"web_fetch_requests":0},"service_tier":"redacted","cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":0},"inference_geo":"redacted","iterations":[],"speed":"redacted","fallback_credit":null},"modelUsage":{},"permission_denials":[],"terminal_reason":"aborted_streaming","fast_mode_state":"redacted","fast_mode_disabled_reason":"redacted","subagent_stats":{"spawned":0,"requested":{"background":0,"foreground":0,"unset":0},"started_in_background":0,"max_depth":0,"spawned_by_subagents":0,"completed":0,"failed":0,"killed":{"parent":0,"user":0,"system":0},"refused":{"depth_limit":0,"concurrency_limit":0,"budget":0},"by_type":{}},"safety_stops":0,"is_error":true,"num_turns":2,"subtype":"error_during_execution","errors":["redacted"],"user_message_uuid":"uuid_1","type":"result","duration_ms":0,"uuid":"uuid_14","user_message_uuids":'"$answered"',"queued_turn_count":0,"result_index":0,"model_usage_since_last_result":{}}'
	if [ -n "$cancel" ] && [ -n "$opening" ]; then
		lifecycle "$opening" cancelled
	fi
}

# flood streams 50 finished text blocks and ends the turn.
flood() {
	turn_open
	k=1
	while [ "$k" -le 50 ]; do
		text_block $((k - 1)) "fake flood $n.$k" "fake flood $n.$k"
		k=$((k + 1))
	done
	turn_close
}

# trickle streams 60 finished text blocks, about 50 ms apart, and ends the turn. With held set, it waits until
# fakeclaude.release exists in its directory before the last block, so the turn stays open until the test releases it.
trickle() {
	held=$1
	turn_open
	k=1
	while [ "$k" -le 60 ]; do
		if [ "$k" -eq 60 ] && [ -n "$held" ]; then
			while [ ! -e fakeclaude.release ]; do
				sleep 0.05
			done
		fi
		pace "$k"
		text_block $((k - 1)) "fake trickle $n.$k" "fake trickle $n.$k"
		k=$((k + 1))
	done
	turn_close
}

# pace waits, while fakeclaude.pace exists in its directory, until the number it holds is at least $1, so a test
# releases a trickle a block at a time by raising it. The test replaces the file whole, so a read sees a number or no
# file. With no fakeclaude.pace a trickle streams without waiting.
pace() {
	while [ -e fakeclaude.pace ]; do
		allowed=$(cat fakeclaude.pace 2>/dev/null)
		if [ "${allowed:-0}" -ge "$1" ]; then
			return
		fi
		sleep 0.01
	done
}

# stall streams the start of a text block, never finishes it, and reads stdin until it ends.
stall() {
	turn_open
	printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}},"session_id":"session_1","parent_tool_use_id":null,"uuid":"uuid_7","api_message_id":"redacted"}'
	printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fake stalling '"$n"'"}},"session_id":"session_1","parent_tool_use_id":null,"uuid":"uuid_8","api_message_id":"redacted"}'
	while next_turn; do
		:
	done
}

# termproof ignores SIGQUIT and SIGTERM, then stalls as stall does, so only a SIGKILL ends it.
termproof() {
	trap '' QUIT TERM
	stall
}

# background starts a background task of the task type $1, streams a text block and ends the turn while the task still
# runs.
background() {
	turn_open
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_fake_1","task_type":"'"$1"'","description":"fake task"}],"session_id":"session_1","uuid":"uuid_t1"}'
	text_block 0 "fake background $n" "fake background $n"
	turn_close
}

# bgagentself starts a background agent, streams a text block and ends the turn while the agent runs, as background does.
# Once fakeclaude.release exists in its directory, the agent ends: claude reports it, lists no task and starts a turn by
# itself, as the task's notification does, which streams a text block "fake agent done n" and ends with no task listed.
# With $1 set to gone, the agent ends with no turn after it, as an agent claude stops between turns does.
bgagentself() {
	turn_open
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_fake_1","task_type":"local_agent","description":"fake agent"}],"session_id":"session_1","uuid":"uuid_t1"}'
	text_block 0 "fake bgagentself $n" "fake bgagentself $n"
	turn_close
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	status=completed
	if [ "$1" = gone ]; then
		status=stopped
	fi
	printf '%s\n' '{"type":"system","subtype":"task_notification","task_id":"task_fake_1","status":"'"$status"'","output_file":"fake.output","summary":"fake agent","session_id":"session_1","uuid":"uuid_t5"}'
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[],"session_id":"session_1","uuid":"uuid_t6"}'
	if [ "$1" = gone ]; then
		return
	fi
	answered='[]'
	answers=
	origin='{"kind":"task-notification","producer":"session-task","runId":"run_fake"}'
	result_index=1
	turn_open
	text_block 0 "fake agent done $n" "fake agent done $n"
	turn_close
}

# bghang starts a background task, streams a text block and holds the turn open with await_interrupt, so the task stays
# listed while the turn runs, and the turn reads stdin as hang does.
bghang() {
	turn_open
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_fake_1","task_type":"local_bash","description":"fake sleep"}],"session_id":"session_1","uuid":"uuid_t1"}'
	text_block 0 "fake bghang $n" "fake bghang $n"
	await_interrupt
}

# leftover starts a task that never exits in a session of its own, as claude starts a background shell task, with its
# stdio closed and the FIFO whose path the prompt names between LEFTOVER: (or LEFTOVERHOLD:) and the next colon open for
# writing on descriptor 3, so the FIFO's reader gets its EOF only once the task has ended. It goes on only once the task
# holds the FIFO, which the task reports on a second FIFO, so no stop of the step can end the task before it has opened
# it. It lists the task as a shell task, as claude lists a Monitor's watch, and streams a text block. With no argument the turn then ends with a not-done
# return, blocked, while the task runs, and the process reads stdin as after any turn, so nothing but a stop ends the task.
# With hold set it opens a foreground Bash tool call instead and reads stdin until it ends, so the turn never ends.
leftover() {
	hold=$1
	fifo=$(printf '%s\n' "$prompt" | sed -n 's/.*LEFTOVER[A-Z]*:\([^:"]*\):.*/\1/p')
	ready="$fifo.ready"
	mkfifo "$ready"
	setsid sh -c 'exec 3>"$1"; printf "\n" >"$2"; exec sleep 2147483647' sh "$fifo" "$ready" </dev/null >/dev/null 2>&1 &
	read -r _ <"$ready"
	rm -f "$ready"
	turn_open
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_fake_1","task_type":"local_bash","description":"fake watch"}],"session_id":"session_1","uuid":"uuid_t1"}'
	text_block 0 "fake leftover $n" "fake leftover $n"
	if [ -n "$hold" ]; then
		assistant_line '{"type":"tool_use","id":"toolu_hold_'"$n"'","name":"Bash","input":{"command":"fake long build"}}'
		while next_turn; do
			:
		done
		return
	fi
	structured='{"status":"blocked","summary":"fake blocked"}'
	turn_close
}

# bgend reports that the background task has ended, then answers as any other prompt does.
bgend() {
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[],"session_id":"session_1","uuid":"uuid_t2"}'
	reply
}

# bgdone answers with a text block and a success result whose structured output is done with no commit. It starts no
# task, so a task listed by an earlier turn is still listed when the turn ends.
bgdone() {
	turn_open
	text_block 0 "fake bgdone $n" "fake bgdone $n"
	structured='{"status":"done","summary":"fake done"}'
	turn_close
}

# bgself starts two background agents, streams a text block and ends the turn with a not-done return while both run. Once
# fakeclaude.release exists in its directory, the first agent ends: claude reports it, reads no stdin and starts a turn by
# itself. That turn has no user_message_uuids, a result_index of 1 and the origin of a task notification, and ends with a
# done return while the second agent still runs.
bgself() {
	held=$1
	turn_open
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_fake_1","task_type":"local_agent","description":"fake agent"},{"task_id":"task_fake_2","task_type":"local_agent","description":"fake agent"}],"session_id":"session_1","uuid":"uuid_t1"}'
	text_block 0 "fake bgself $n" "fake bgself $n"
	structured='{"status":"needs_context","summary":"fake waiting"}'
	turn_close
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	printf '%s\n' '{"type":"system","subtype":"task_updated","task_id":"task_fake_1","patch":{"status":"completed","end_time":0},"session_id":"session_1","uuid":"uuid_t4"}'
	printf '%s\n' '{"type":"system","subtype":"task_notification","task_id":"task_fake_1","status":"completed","output_file":"fake.output","summary":"fake agent","session_id":"session_1","uuid":"uuid_t5"}'
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_fake_2","task_type":"local_agent","description":"fake agent"}],"session_id":"session_1","uuid":"uuid_t6"}'
	answered='[]'
	answers=
	turn_open
	text_block 0 "fake self $n" "fake self $n"
	if [ -n "$held" ]; then
		while [ ! -e fakeclaude.open ]; do
			sleep 0.05
		done
	fi
	structured='{"status":"done","summary":"fake done"}'
	origin='{"kind":"task-notification","producer":"session-task","runId":"run_fake"}'
	result_index=1
	turn_close
}

# bgtool TOOL starts a background shell task through a TOOL tool call, Bash with run_in_background or Monitor, as
# claude does: the tool_use, the task listed, then the task_started line that names its tool_use_id, and the call's
# result. Claude lists the task before it reports the task started.
# It ends the turn with a not-done return while the task runs. Once fakeclaude.release exists in its directory, the task
# completes and claude starts a turn by itself, as the task's notification does, which ends with a done return.
bgtool() {
	turn_open
	assistant_line '{"type":"tool_use","id":"toolu_bgtool_'"$n"'","name":"'"$1"'","input":{"command":"fake long check","run_in_background":true}}'
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_fake_bgtool","task_type":"local_bash","description":"fake long check"}],"session_id":"session_1","uuid":"uuid_t2"}'
	printf '%s\n' '{"type":"system","subtype":"task_started","task_id":"task_fake_bgtool","tool_use_id":"toolu_bgtool_'"$n"'","description":"fake long check","task_type":"local_bash","session_id":"session_1","uuid":"uuid_t1"}'
	printf '%s\n' '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"running in the background","tool_use_id":"toolu_bgtool_'"$n"'"}]},"parent_tool_use_id":null,"session_id":"session_1","uuid":"uuid_27","timestamp":"redacted"}'
	text_block 0 "fake bgtool $n" "fake bgtool $n"
	structured='{"status":"blocked","summary":"fake check still running"}'
	turn_close
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	printf '%s\n' '{"type":"system","subtype":"task_updated","task_id":"task_fake_bgtool","patch":{"status":"completed","end_time":0},"session_id":"session_1","uuid":"uuid_t4"}'
	printf '%s\n' '{"type":"system","subtype":"task_notification","task_id":"task_fake_bgtool","status":"completed","output_file":"fake.output","summary":"fake long check","session_id":"session_1","uuid":"uuid_t5"}'
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[],"session_id":"session_1","uuid":"uuid_t6"}'
	answered='[]'
	answers=
	turn_open
	text_block 0 "fake self $n" "fake self $n"
	structured='{"status":"done","summary":"fake done"}'
	origin='{"kind":"task-notification","producer":"session-task","runId":"run_fake"}'
	result_index=1
	turn_close
}

# bgselfmid starts a background task, streams a text block and ends the turn while the task runs, as background does. Once
# fakeclaude.release exists in its directory, the task ends and claude starts a turn by itself, as the task's notification
# does, with no prompt. That turn makes a Bash tool call and reads the next line from stdin while the call runs, then ends
# the call with its result, which takes that line in (see tool_fold), so the turn lists that line's uuid as answered. It
# ends with a done return that carries the task's origin.
bgselfmid() {
	turn_open
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_fake_1","task_type":"local_bash","description":"fake sleep"}],"session_id":"session_1","uuid":"uuid_t1"}'
	text_block 0 "fake bgselfmid $n" "fake bgselfmid $n"
	turn_close
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	printf '%s\n' '{"type":"system","subtype":"task_notification","task_id":"task_fake_1","status":"completed","output_file":"fake.output","summary":"fake sleep","session_id":"session_1","uuid":"uuid_t5"}'
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[],"session_id":"session_1","uuid":"uuid_t6"}'
	answered='[]'
	answers=
	origin='{"kind":"task-notification","producer":"session-task","runId":"run_fake"}'
	result_index=1
	turn_open
	tool_fold selfmid
}

# subagent launches a subagent in the background, as an Agent tool call with run_in_background does: its turn makes the
# tool call, lists the subagent as a background task and ends while it runs. Once fakeclaude.release exists in its
# directory, the subagent streams a text block "fake subagent n" and makes a Read tool call, every line under the
# parent_tool_use_id of the Agent call, with no turn of the main conversation open. With $1 set to self, it then waits until
# fakeclaude.open exists, ends the task and starts a turn by itself, as the task's notification does: that turn streams a
# main-conversation text block "fake notified n", then reads stdin until an interrupt ends it, as hang does.
subagent() {
	turn_open
	assistant_line '{"type":"tool_use","id":"toolu_agent_'"$n"'","name":"Agent","input":{"description":"fake","prompt":"fake","run_in_background":true}}'
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_fake_1","task_type":"local_agent","description":"fake agent"}],"session_id":"session_1","uuid":"uuid_t1"}'
	text_block 1 "fake launched $n" "fake launched $n"
	turn_close
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	parent='"toolu_agent_'"$n"'"'
	text_block 0 "fake subagent $n" "fake " "subagent $n"
	assistant_line '{"type":"tool_use","id":"toolu_sub_'"$n"'","name":"Read","input":{"file_path":"/home/user/project/a"}}'
	parent=null
	if [ "$1" != self ]; then
		return
	fi
	while [ ! -e fakeclaude.open ]; do
		sleep 0.05
	done
	printf '%s\n' '{"type":"system","subtype":"background_tasks_changed","tasks":[],"session_id":"session_1","uuid":"uuid_t6"}'
	answered='[]'
	answers=
	turn_open
	text_block 0 "fake notified $n" "fake notified $n"
	await_interrupt
}

# tasks makes an Agent tool call, starts task_fake_agent for it as a local agent of general-purpose and
# task_fake_shell as a local bash task, reports the agent's progress with its last tool and then with a summary, ends
# the agent with a completed notification, and ends the turn while the shell task still runs. The second progress
# names no description, so the agent's description comes from its start.
tasks() {
	turn_open
	assistant_line '{"type":"tool_use","id":"toolu_agent_'"$n"'","name":"Agent","input":{"description":"fake","prompt":"fake","run_in_background":true}}'
	printf '%s\n' '{"type":"system","subtype":"task_started","task_id":"task_fake_agent","tool_use_id":"toolu_agent_'"$n"'","description":"fake agent","task_type":"local_agent","subagent_type":"general-purpose","session_id":"session_1","uuid":"uuid_t1"}'
	printf '%s\n' '{"type":"system","subtype":"task_started","task_id":"task_fake_shell","tool_use_id":null,"description":"fake sleep","task_type":"local_bash","session_id":"session_1","uuid":"uuid_t2"}'
	printf '%s\n' '{"type":"system","subtype":"task_progress","task_id":"task_fake_agent","tool_use_id":"toolu_agent_'"$n"'","description":"fake agent","subagent_type":"general-purpose","usage":{"total_tokens":10,"tool_uses":1,"duration_ms":5},"last_tool_name":"Read","session_id":"session_1","uuid":"uuid_t3"}'
	printf '%s\n' '{"type":"system","subtype":"task_progress","task_id":"task_fake_agent","usage":{"total_tokens":20,"tool_uses":2,"duration_ms":9},"summary":"fake reading the agent","session_id":"session_1","uuid":"uuid_t4"}'
	printf '%s\n' '{"type":"system","subtype":"task_notification","task_id":"task_fake_agent","tool_use_id":"toolu_agent_'"$n"'","status":"completed","output_file":"fake.output","summary":"fake agent finished","session_id":"session_1","uuid":"uuid_t5"}'
	turn_close
}

# pair answers with one assistant line that carries two finished text blocks, so one stdout line yields two events.
pair() {
	turn_open
	assistant_line '{"type":"text","text":"fake pair '"$n"'.1"},{"type":"text","text":"fake pair '"$n"'.2"}'
	turn_close
}

# stepdone starts a turn, waits until fakeclaude.release exists in its directory, makes an empty commit there, and ends
# the turn with a success result whose structured output returns that commit as done, unless the Engineer only returns its status.
stepdone() {
	turn_open
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	git -c user.name=fake -c user.email=fake@example.invalid -c commit.gpgsign=false commit -q --allow-empty \
		-m "fake done $n"
	if [ "$mode" = engineerdone ]; then
		structured='{"status":"done"}'
	else
		structured='{"status":"done","summary":"fake done","commit":"'"$(git rev-parse HEAD)"'"}'
	fi
	turn_close
}

# readdone starts a turn, waits until fakeclaude.release exists in its directory, and ends the turn with a success result
# whose structured output is done with no commit. It writes nothing, so a read-only step's checkout stays as it started.
readdone() {
	turn_open
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	structured='{"status":"done","summary":"fake done"}'
	turn_close
}

# holdquit installs its trap before the result that starts the stop. The trap opens the release FIFO for both reading
# and writing so it need not wait for the test's writer to open it. The status line wakes the stopped session's reader,
# so the pump can end while the fake is still in the trap.
holdquit() {
	turn_open
	IFS= read -r _ < fakeclaude.turn
	trap 'wait_for_quit_release 3<>fakeclaude.quit' QUIT
	turn_close
}

wait_for_quit_release() {
	printf '%s\n' '{"type":"system","subtype":"status","status":null,"session_id":"session_1"}'
	IFS= read -r _ <&3
	exit 0
}

# Answer the actual admission step for synthetic remote routing fixtures.
# Only approve the numbered rows in this prompt. The broker checks each place.
memberadmission() {
	turn_open
	rows=$(printf '%s\n' "$prompt" | grep -o 'row [0-9][0-9]* request=' | cut -d ' ' -f 2 | paste -sd, -)
	structured='{"status":"done","decisions":[{"rows":['"$rows"'],"choice":"approve","place":1,"seconds":0,"reason":"fixture"}]}'
	turn_close
}

# judgeholds waits until fakeclaude.release exists in its directory, then ends the turn with a success result whose
# structured output holds the one assertion JUDGEHOLDS, as a judge's return does.
judgeholds() {
	turn_open
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	structured='{"status":"done","results":[{"assertion":"JUDGEHOLDS","kind":"must","result":"holds","evidence":"fake"}],'
	structured="$structured"'"findings":[],"observations":[],"missing_evidence":[],"test_runner_requests":[]}'
	turn_close
}

# The greeting fixture's integrated review includes the writing step's
# RELEASEDONE instruction. Answer the two proof claims before that step runs.
greetingreview() {
	turn_open
	claim='"action":"SUCCEEDED","basis":"TestGreeting on the candidate","reason":"The greeting is hello","execution":"SUCCEEDED","executionReason":"go test passed","assertion":"SUCCEEDED","assertionReason":"TestGreeting checks the returned string","reviewUncertainties":[]'
	structured='{"status":"done","reason":"Reviewed the greeting change","challenges":['
	structured=$structured'{"source":"agreement","duty":"conformance","challenge":"Expected greeting","finding":"Returns hello","blocking":false,"claims":[1,2]},'
	structured=$structured'{"source":"risk","duty":"performance","challenge":"Extra work","finding":"Constant return","blocking":false,"claims":[]},'
	structured=$structured'{"source":"risk","duty":"security","challenge":"External inputs","finding":"No inputs","blocking":false,"claims":[]},'
	structured=$structured'{"source":"before-after","duty":"assurance","challenge":"Regression coverage","finding":"TestGreeting went from red to green","blocking":false,"claims":[1,2]},'
	structured=$structured'{"source":"destination","duty":"release","challenge":"Release target","finding":"Local main","blocking":false,"claims":[]}],'
	structured=$structured'"claims":[{"index":1,'"$claim"'},{"index":2,'"$claim"'}]}'
	turn_close
}

# releasedone starts a turn, waits until fakeclaude.release exists in its directory, makes an empty commit there, and ends
# the turn with a success result whose structured output returns that commit as the step's one commit, with its evidence.
# The evidence holds JUDGERELEASED, so a release judge's prompt, which carries that evidence, is answered as a judge.
releasedone() {
	turn_open
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	git -c user.name=fake -c user.email=fake@example.invalid -c commit.gpgsign=false commit -q --allow-empty \
		-m "fake release $n"
	head=$(git rev-parse HEAD)
	structured='{"status":"done","commit":"'"$head"'","commits":["'"$head"'"],"evidence":"fake release evidence JUDGERELEASED"}'
	turn_close
}

# judgereleased waits until fakeclaude.release exists in its directory, then ends the turn with a success result whose
# structured output releases the epic with no uncovered postcondition, as a release judge's return does.
judgereleased() {
	turn_open
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	structured='{"status":"done","released":true,"uncovered":[]}'
	turn_close
}

# fold waits until fakeclaude.release exists in its directory, then folds the next line it reads from stdin into its
# turn with tool_fold, so the turn streams one text block and ends with a success result that lists both uuids as
# answered.
fold() {
	turn_open
	while [ ! -e fakeclaude.release ]; do
		sleep 0.05
	done
	tool_fold fold
}

# midturn opens a turn and folds the next line it reads from stdin into it with tool_fold.
midturn() {
	turn_open
	tool_fold midturn
}

# tool_fold WORD makes a Bash tool call, reads the next line from stdin while the call runs, then ends the call with its
# result, which takes that line in, and streams one text block "fake WORD n" before the turn ends.
tool_fold() {
	assistant_line '{"type":"tool_use","id":"toolu_'"$1"'_'"$n"'","name":"Bash","input":{"command":"fake"}}'
	next_turn
	printf '%s\n' '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"fake '"$1"' '"$n"'","tool_use_id":"toolu_'"$1"'_'"$n"'"}]},"parent_tool_use_id":null,"session_id":"session_1","uuid":"uuid_27","timestamp":"redacted"}'
	take_in
	text_block 0 "fake $1 $n" "fake $1 $n"
	turn_close
}

# waitopen writes nothing, its queued line included, until fakeclaude.open exists in its directory. Then it writes the
# queued line of the prompt that opens its turn, and answers as reply does.
waitopen() {
	while [ ! -e fakeclaude.open ]; do
		sleep 0.05
	done
	if [ -n "$uuid" ]; then
		lifecycle "$uuid" queued
	fi
	reply
}

# die streams the start of a text block and one delta of it, writes fake died to stderr and exits with status 3.
# daemon starts a daemon with its stdio closed, in a session of its own, and leaves it running. The daemon writes its
# own pid to fakeclaude.daemon and then becomes a sleep. daemon waits until that pid is written and answers as reply
# does. The subshell that starts the daemon exits at once, so the daemon is no child of this claude.
daemon() {
	(setsid sh -c 'echo $$ > fakeclaude.daemon.tmp && mv fakeclaude.daemon.tmp fakeclaude.daemon; exec sleep 3600' \
		</dev/null >/dev/null 2>&1 &)
	until [ -e fakeclaude.daemon ]; do
		sleep 0.01
	done
	reply
}

# gradle_build runs $FAKE_GRADLE in this directory with its output dropped, then answers "fake gradle ok n" when it exited
# 0 and "fake gradle failed n" otherwise. The session's login shell resets PATH, so the fake is named by its path.
gradle_build() {
	outcome=failed
	if "$FAKE_GRADLE" </dev/null >/dev/null 2>&1; then
		outcome=ok
	fi
	turn_open
	text_block 0 "fake gradle $outcome $n" "fake gradle $outcome $n"
	turn_close
}

# diequeued streams a text block, then reads the next line from stdin while its turn runs. That line is queued, as
# next_turn queues it, and is never started: the process exits with status 0 once it has read the line.
diequeued() {
	turn_open
	text_block 0 "fake diequeued $n" "fake diequeued $n"
	next_turn
	exit 0
}

# discardqueued streams a text block, then reads the next line from stdin while its turn runs, which queues that line, as
# next_turn queues it. It reports each queued line discarded, then exits with status 0 without starting it.
discardqueued() {
	turn_open
	text_block 0 "fake discardqueued $n" "fake discardqueued $n"
	next_turn
	for u in $queue; do
		lifecycle "$u" discarded
	done
	exit 0
}

die() {
	turn_open
	printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}},"session_id":"session_1","parent_tool_use_id":null,"uuid":"uuid_7","api_message_id":"redacted"}'
	printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fake dying '"$n"'"}},"session_id":"session_1","parent_tool_use_id":null,"uuid":"uuid_8","api_message_id":"redacted"}'
	printf '%s\n' 'fake died' >&2
	exit 3
}

# A QUIT ends the fake at once, as real claude, a node process, ends on it. Bash ignores QUIT while it waits in read, so
# the trap exits there. It is set before the pid is written, since a test takes the pid as the fake being ready to stop;
# a prompt that needs QUIT ignored sets its own trap (see termproof).
trap 'exit 0' QUIT
echo $$ > fakeclaude.pid.tmp && mv fakeclaude.pid.tmp fakeclaude.pid
printf '%s\n' "$*" >> fakeclaude.args

# agent_tools prints the tools array of the agent named $agent in the --agents JSON $agents_flag, and returns 1 when that
# definition has none. The array is the agent's own only when no other agent's definition opens before it.
agent_tools() {
	key='"'"$agent"'":{'
	case $agents_flag in
		*"$key"*) ;;
		*) return 1 ;;
	esac
	rest=${agents_flag#*"$key"}
	case $rest in
		*'"tools":['*) ;;
		*) return 1 ;;
	esac
	before=${rest%%'"tools":['*}
	case $before in
		*'":{'*) return 1 ;;
	esac
	rest=${rest#"$before"'"tools":['}
	printf '%s' "${rest%%']'*}"
}

# A start with --resume continues the prompt count of the earlier start, and only resumes session_1. Its init lists the
# --agent of the start, and the tools of that agent's --agents definition when the definition has a tools array.
resume=
agent=
agents_flag=
prev=
for arg in "$@"; do
	if [ "$prev" = --resume ]; then
		resume=$arg
	fi
	if [ "$prev" = --agent ]; then
		agent=$arg
	fi
	if [ "$prev" = --agents ]; then
		agents_flag=$arg
	fi
	prev=$arg
done
# The tools the init lists are those of the --agent's definition when it restricts them, and otherwise a full set that
# holds StructuredOutput.
tools='"Bash","Edit","NotebookEdit","Read","Skill","StructuredOutput","Task","ToolSearch","WebSearch","Write"'
if [ -n "$agent" ] && [ -n "$agents_flag" ] && listed=$(agent_tools); then
	tools=$listed
fi
structured_tool=
case $tools in
	*'"StructuredOutput"'*) structured_tool=1 ;;
esac
n=0
parent=null
queue=
answers=
if [ -n "$resume" ]; then
	if [ "$resume" != session_1 ]; then
		echo "fake claude: no conversation with id $resume" >&2
		exit 1
	fi
	n=$(cat fakeclaude.n 2>/dev/null || echo 0)
fi
while next; do
	case $line in
		*'"type":"user"'*)
			n=$((n + 1))
			printf '%s\n' "$n" > fakeclaude.n
			line_uuid
			uuid=$line_uuid
			answered='["'"$uuid"'"]'
			answers=$uuid
			prompt=$line
			if [ -e fakeclaude.next ]; then
				prompt=$(cat fakeclaude.next)
				rm -f fakeclaude.next
			fi
			omit_agent=
			case $prompt in
				*NOAGENT*) omit_agent=1 ;;
			esac
			structured=
			origin=
			result_index=0
			is_error=false
			result_text=redacted
			terminal_reason=completed
			case $prompt in
				*"Integrated release review."*"TestGreeting"*) mode=greetingreview ;;
				*"Row numbers apply only to this step."*) mode=memberadmission ;;
				*LEFTOVERHOLD:*) mode=leftoverhold ;;
				*LEFTOVER:*) mode=leftover ;;
				*TASKS*) mode=tasks ;;
				*ASK*) mode=ask ;;
				*PERMIT*) mode=permit ;;
				*BGHANG*) mode=bghang ;;
				*HANG*) mode=hang ;;
				*FLOOD*) mode=flood ;;
				*TRICKLEHELD*) mode=trickleheld ;;
				*TRICKLE*) mode=trickle ;;
				*STALL*) mode=stall ;;
				*TERMPROOF*) mode=termproof ;;
				*HOLDQUIT*) mode=holdquit ;;
				*DIEQUEUED*) mode=diequeued ;;
				*DISCARDQUEUED*) mode=discardqueued ;;
				*DIE*) mode=die ;;
				*BACKGROUND*) mode=background ;;
				*BGAGENTSELF*) mode=bgagentself ;;
				*BGAGENTGONE*) mode=bgagentgone ;;
				*BGAGENT*) mode=bgagent ;;
				*BGEND*) mode=bgend ;;
				*BGDONE*) mode=bgdone ;;
				*BGBASH*) mode=bgbash ;;
				*BGMONITOR*) mode=bgmonitor ;;
				*BGSELFHELD*) mode=bgselfheld ;;
				*BGSELFMID*) mode=bgselfmid ;;
				*BGSELF*) mode=bgself ;;
				*SUBAGENTSELF*) mode=subagentself ;;
				*SUBAGENT*) mode=subagent ;;
				*PAIR*) mode=pair ;;
				*READDONE*) mode=readdone ;;
				*ENGINEERDONE*) mode=engineerdone ;;
				*STEPDONE*) mode=stepdone ;;
				*JUDGEHOLDS*) mode=judgeholds ;;
				*JUDGERELEASED*) mode=judgereleased ;;
				*RELEASEDONE*) mode=releasedone ;;
				*FOLD*) mode=fold ;;
				*MIDTURN*) mode=midturn ;;
				*WAITOPEN*) mode=waitopen ;;
				*TOOLREFUSED*) mode=toolrefused ;;
				*REFUSEDPTL*) mode=refusedptl ;;
				*REFUSED*) mode=refused ;;
				*APIERROR*) mode=apierror ;;
				*ERRORRETURN*) mode=errorreturn ;;
				*LIMITNORESET*) mode=limitnoreset ;;
				*LIMIT*) mode=limit ;;
				*DAEMON*) mode=daemon ;;
				*GRADLE*) mode=gradle ;;
				*) mode=reply ;;
			esac
			# A prompt that plays WAITOPEN writes its queued line from waitopen, once fakeclaude.open exists.
			if [ -n "$uuid" ] && [ "$mode" != waitopen ]; then
				lifecycle "$uuid" queued
			fi
			case $mode in
				leftoverhold) leftover hold ;;
				leftover) leftover ;;
				tasks) tasks ;;
				ask) ask ;;
				permit) permit ;;
				bghang) bghang ;;
				hang) hang ;;
				flood) flood ;;
				trickleheld) trickle held ;;
				trickle) trickle ;;
				stall) stall ;;
				termproof) termproof ;;
				holdquit) holdquit ;;
				diequeued) diequeued ;;
				discardqueued) discardqueued ;;
				die) die ;;
				background) background local_bash ;;
				bgagentself) bgagentself ;;
				bgagentgone) bgagentself gone ;;
				bgagent) background local_agent ;;
				bgend) bgend ;;
				bgdone) bgdone ;;
				bgbash) bgtool Bash ;;
				bgmonitor) bgtool Monitor ;;
				bgselfheld) bgself held ;;
				bgselfmid) bgselfmid ;;
				bgself) bgself ;;
				subagentself) subagent self ;;
				subagent) subagent ;;
				pair) pair ;;
				readdone) readdone ;;
				engineerdone|stepdone) stepdone ;;
				greetingreview) greetingreview ;;
				memberadmission) memberadmission ;;
				judgeholds) judgeholds ;;
				judgereleased) judgereleased ;;
				releasedone) releasedone ;;
				fold) fold ;;
				midturn) midturn ;;
				waitopen) waitopen ;;
				toolrefused) toolrefused ;;
				refusedptl) refused prompt_too_long ;;
				refused) refused blocking_limit ;;
				apierror) apierror ;;
				errorreturn) errorreturn ;;
				limitnoreset) limit noreset ;;
				limit) limit ;;
				daemon) daemon ;;
				gradle) gradle_build ;;
				reply) reply ;;
			esac
			;;
		*'"cancel_async_message"'*) cancel_async ;;
		*'"subtype":"interrupt"'*)
			# No turn runs, so an interrupt has no turn to end and no queue to cancel: only cancel_queued is answered.
			case $line in
				*'"cancel_queued":true'*) control_success '{"still_queued":[],"cancelled":[]}' ;;
			esac
			;;
	esac
done
