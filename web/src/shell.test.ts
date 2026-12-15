import assert from "node:assert/strict";
import test from "node:test";
import { toolSummary } from "./shell";

test("only a literal Codex launcher is removed, including escaped apostrophes", () => {
  const summary = (command: string) => toolSummary("commandExecution", command);
  assert.equal(summary("/run/current-system/sw/bin/zsh -lc 'git status'"), "git status");
  assert.equal(summary("bash -c \"pwd\""), "pwd");
  assert.equal(summary("/bin/sh -c ls"), "ls");
  assert.equal(summary(String.raw`zsh -lc 'echo '\''hello'\'''`), "echo 'hello'");
  for (const raw of ["git diff", "ksh -c 'abc' xyz", "zsh -lc 'ls' && pwd", "zsh -lc 'abc", "zsh -lc \"$var\"", "env sh -c 'test'"]) {
    assert.equal(summary(raw), raw);
  }
  assert.equal(toolSummary("Bash", "sh -c 'test'"), "sh -c 'test'");
});

test("Codex can switch quote styles within one argument or escape quotes and backslashes", () => {
  const prefix = "/run/current-system/sw/bin/zsh -lc ";
  const summary = (script: string) => toolSummary("commandExecution", prefix + script);
  // Actual command strings from Codex, after decoding the event JSON.
  assert.equal(summary(String.raw`"git status --short && echo 'foo' && printf \"%s\\n\" 'bar'"`),
    String.raw`git status --short && echo 'foo' && printf "%s\n" 'bar'`);
  assert.equal(summary(String.raw`"printf '%s\\n' \""'$HOME" | grep '"'work'"`),
    String.raw`printf '%s\n' "$HOME" | grep 'work'`);
  assert.equal(summary(String.raw`"echo \$HOME && echo \"hello\""`), 'echo $HOME && echo "hello"');
  assert.equal(summary(`'echo one\necho '"two"`), "echo one\necho two");
  for (const raw of [`"test" > out`, `'echo ok' abc`, `"test" && ls`, `"test"$(pwd)`]) {
    assert.equal(summary(raw), prefix + raw);
  }
});

test("an activity preview may end inside the outer quote or escape", () => {
  const start = '/run/current-system/sw/bin/zsh -lc "git log --oneline';
  assert.equal(toolSummary("commandExecution", start, "preview"), "git log --oneline…");
  assert.equal(toolSummary("commandExecution", start + "\\", "preview"), "git log --oneline…");
  assert.equal(toolSummary("commandExecution", start + '" | head', "preview"), start + '" | head');
  assert.equal(toolSummary("commandExecution", start), start);
});
