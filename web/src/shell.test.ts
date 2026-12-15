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
