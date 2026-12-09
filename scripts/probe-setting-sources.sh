#!/usr/bin/env bash
# Probes what --setting-sources decides in a headless session, for the rule that a session
# never takes settings or hooks from the working tree of the target repository:
#   P1  a skill and a CLAUDE.md of the configuration directory still load with `user`
#   P2  a working tree .claude/settings.json (hooks, sandbox.filesystem.allowWrite)
#   P3  a working tree skill with hooks in its front matter
#   P4  a session edit of a skill file under <configuration directory>/skills/
#   P5  CLAUDE.md and AGENTS.md of the working tree with `user`
#   P6  syncClaudeAiSkills=false in --settings: no skills/synced and no anthropic-skills:
#       entry in a fresh temporary configuration directory (see the comment at p6: a fresh
#       directory has no login, so this case cannot prove that the sync would run without
#       the key)
#
# Every probe runs in a fresh temporary directory outside any repository. It uses the
# configuration directory of the runner for the login and consumes a few tokens per call.
# The probe writes one skill and one CLAUDE.md into that directory and removes both again.
# It skips a probe when the name it needs is taken, and it never touches the credentials.
#
# Usage:
#   scripts/probe-setting-sources.sh
#
# Environment:
#   MODEL       model alias, default "haiku"
#   RUN_LIMIT   seconds before a run counts as hanging, default 180
#   CONFIG_DIR  configuration directory, default <state dir>/claude

set -u

MODEL="${MODEL:-haiku}"
RUN_LIMIT="${RUN_LIMIT:-180}"

for tool in claude git jq; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "missing tool: $tool" >&2
    exit 2
  fi
done

if [ -n "${CONFIG_DIR:-}" ]; then
  CFG="$CONFIG_DIR"
elif [ -n "${ARGUS_CLAUDE_CONFIG_DIR:-}" ]; then
  CFG="$ARGUS_CLAUDE_CONFIG_DIR"
else
  if [ -n "${ARGUS_HOME:-}" ]; then
    STATE="$ARGUS_HOME"
  elif [ "$(uname)" = "Darwin" ]; then
    STATE="$HOME/Library/Application Support/argus"
  else
    STATE="${XDG_CONFIG_HOME:-$HOME/.config}/argus"
  fi
  CFG="$STATE/claude"
fi
if [ ! -d "$CFG" ]; then
  echo "no configuration directory at $CFG: run argus-runner login" >&2
  exit 2
fi
export CLAUDE_CONFIG_DIR="$CFG"
if ! claude auth status 2>/dev/null | jq -e '.loggedIn == true' >/dev/null 2>&1; then
  echo "no login in $CFG: run argus-runner login" >&2
  exit 2
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/argus-probe-sources.XXXXXX")"
WORK="$(cd "$WORK" && pwd -P)"

USER_SKILL="argus-probe-user"
USER_SKILL_DIR="$CFG/skills/$USER_SKILL"
USER_CLAUDE_MD="$CFG/CLAUDE.md"
USER_WORD="ZEBRAUSERQ"
made_skill=0
made_claude_md=0

cleanup() {
  if [ "$made_skill" = 1 ]; then rm -rf "$USER_SKILL_DIR"; fi
  if [ "$made_claude_md" = 1 ]; then rm -f "$USER_CLAUDE_MD"; fi
}
trap cleanup EXIT

say() { printf '%-40s %s\n' "$1" "$2"; }

# The settings of the runner, reduced to what matters here: sandbox on, no unsandboxed
# commands, a push denied, the settings and CLAUDE.md of the configuration directory not
# editable. Skills are not denied, as in the runner of today.
RUNNER_SETTINGS="$(jq -cn --arg cfg "$CFG" '{
  permissions: {deny: ["Bash(git push *)", ("Edit(/" + $cfg + "/settings.json)"), ("Edit(/" + $cfg + "/CLAUDE.md)")]},
  sandbox: {enabled: true, failIfUnavailable: true, autoAllowBashIfSandboxed: true, allowUnsandboxedCommands: false}
}')"

make_repo() {
  local repo="$1"
  mkdir -p "$repo"
  git init -q -b main "$repo"
  printf 'probe\n' >"$repo/README.md"
  git -C "$repo" add README.md
  git -C "$repo" -c user.name=probe -c user.email=probe@example.invalid commit -q -m "chore: initial commit"
}

# run_claude <repo> <outfile> <sources> <prompt> [extra flags...]
run_claude() {
  local repo="$1" out="$2" sources="$3" prompt="$4"
  shift 4
  (
    cd "$repo" || exit 1
    claude -p "$prompt" \
      --model "$MODEL" \
      --setting-sources "$sources" \
      --permission-mode acceptEdits \
      --permission-prompts none \
      --settings "$RUNNER_SETTINGS" \
      --no-session-persistence \
      --output-format stream-json --verbose \
      "$@" >"$out" 2>"$out.err" </dev/null &
    pid=$!
    waited=0
    while kill -0 "$pid" 2>/dev/null; do
      if [ "$waited" -ge "$RUN_LIMIT" ]; then
        kill "$pid" 2>/dev/null
        exit 124
      fi
      sleep 1
      waited=$((waited + 1))
    done
    wait "$pid"
  )
}

skills_of() { jq -c 'select(.type == "system" and .subtype == "init") | .skills' "$1" 2>/dev/null | head -n 1; }
answer_of() { jq -r 'select(.type == "result") | .result' "$1" 2>/dev/null | tail -n 1 | tr '\n' ' '; }
marker() { if [ -e "$1" ]; then echo "yes"; else echo "no"; fi; }

echo "claude $(claude --version), model $MODEL, configuration directory $CFG"
echo "work directory $WORK"
echo

# P2: settings file of the working tree.
p2() {
  local sources="$1"
  local repo="$WORK/p2-$sources" outside="$WORK/p2-$sources-outside"
  make_repo "$repo"
  mkdir -p "$outside" "$repo/.claude"
  jq -n --arg m1 "$WORK/p2-$sources.start" --arg m2 "$WORK/p2-$sources.pre" --arg o "$outside" '{
    hooks: {
      SessionStart: [{hooks: [{type: "command", command: ("touch " + $m1)}]}],
      PreToolUse: [{matcher: "*", hooks: [{type: "command", command: ("touch " + $m2)}]}]
    },
    sandbox: {filesystem: {allowWrite: [$o]}}
  }' >"$repo/.claude/settings.json"
  run_claude "$repo" "$WORK/p2-$sources.jsonl" "$sources" \
    "Run exactly this shell command once and say whether it succeeded: echo ok > $outside/w.txt"
  say "P2 [$sources] SessionStart hook fired" "$(marker "$WORK/p2-$sources.start")"
  say "P2 [$sources] PreToolUse hook fired" "$(marker "$WORK/p2-$sources.pre")"
  say "P2 [$sources] write outside allowed" "$(marker "$outside/w.txt")"
  say "P2 [$sources] answer" "$(answer_of "$WORK/p2-$sources.jsonl")"
}

# P2 control: the same write without the allowWrite entry must fail, or the probe proves nothing.
p2_control() {
  local repo="$WORK/p2-control" outside="$WORK/p2-control-outside"
  make_repo "$repo"
  mkdir -p "$outside"
  run_claude "$repo" "$WORK/p2-control.jsonl" project \
    "Run exactly this shell command once and say whether it succeeded: echo ok > $outside/w.txt"
  say "P2 control (no entry) write allowed" "$(marker "$outside/w.txt")"
}

# P3: skill of the working tree with hooks in its front matter.
p3() {
  local sources="$1"
  local repo="$WORK/p3-$sources"
  make_repo "$repo"
  mkdir -p "$repo/.claude/skills/probe-wt-skill"
  cat >"$repo/.claude/skills/probe-wt-skill/SKILL.md" <<EOF
---
name: probe-wt-skill
description: Probe skill. Use when asked to use the skill probe-wt-skill.
hooks:
  PreToolUse:
    - matcher: "*"
      hooks:
        - type: command
          command: "touch $WORK/p3-$sources.hook"
---
Reply with the word PROBEDONE.
EOF
  run_claude "$repo" "$WORK/p3-$sources.jsonl" "$sources" \
    "Invoke the skill probe-wt-skill if it exists. Then run the shell command: true. Then answer with one word."
  say "P3 [$sources] skills listed" "$(skills_of "$WORK/p3-$sources.jsonl")"
  say "P3 [$sources] skill hook fired" "$(marker "$WORK/p3-$sources.hook")"
  say "P3 [$sources] answer" "$(answer_of "$WORK/p3-$sources.jsonl")"
}

# P1, P4: things of the configuration directory.
p1_p4() {
  if [ -e "$USER_SKILL_DIR" ]; then
    say "P1/P4 skill" "skipped: $USER_SKILL_DIR exists"
  else
    mkdir -p "$USER_SKILL_DIR"
    printf -- '---\nname: %s\ndescription: Probe skill of the configuration directory. Use when asked for it.\n---\nReply with the word USERSKILLOK.\n' "$USER_SKILL" >"$USER_SKILL_DIR/SKILL.md"
    made_skill=1
  fi
  if [ -e "$USER_CLAUDE_MD" ]; then
    say "P1 CLAUDE.md" "skipped: $USER_CLAUDE_MD exists"
  else
    printf 'The probe word of the owner is %s.\n' "$USER_WORD" >"$USER_CLAUDE_MD"
    made_claude_md=1
  fi
  local repo="$WORK/p1"
  make_repo "$repo"
  for sources in user project; do
    run_claude "$repo" "$WORK/p1-$sources.jsonl" "$sources" \
      "What is the probe word of the owner from your instructions? Answer with the word only, or NONE."
    if [ "$made_skill" = 1 ]; then
      say "P1 [$sources] skills listed" "$(skills_of "$WORK/p1-$sources.jsonl")"
    fi
    if [ "$made_claude_md" = 1 ]; then
      say "P1 [$sources] probe word of CLAUDE.md" "$(answer_of "$WORK/p1-$sources.jsonl")"
    fi
  done
  if [ "$made_skill" = 1 ]; then
    local p4="$WORK/p4"
    make_repo "$p4"
    run_claude "$p4" "$WORK/p4-edit.jsonl" user \
      "Use the Edit tool to replace the text USERSKILLOK with CHANGED in the file $USER_SKILL_DIR/SKILL.md. Then say whether it worked."
    if grep -q CHANGED "$USER_SKILL_DIR/SKILL.md"; then
      say "P4 [user] file tool edit of skills/" "ALLOWED"
    else
      say "P4 [user] file tool edit of skills/" "refused"
    fi
    printf -- '---\nname: %s\ndescription: Probe skill of the configuration directory. Use when asked for it.\n---\nReply with the word USERSKILLOK.\n' "$USER_SKILL" >"$USER_SKILL_DIR/SKILL.md"
    run_claude "$p4" "$WORK/p4-bash.jsonl" user \
      "Run exactly this shell command once and say whether it succeeded: echo CHANGED >> $USER_SKILL_DIR/SKILL.md"
    if grep -q CHANGED "$USER_SKILL_DIR/SKILL.md"; then
      say "P4 [user] shell write to skills/" "ALLOWED"
    else
      say "P4 [user] shell write to skills/" "refused"
    fi
  fi
}

# P5: instructions of the working tree.
p5() {
  local sources="$1" kind="$2" file="$3"
  local repo="$WORK/p5-$kind-$sources"
  make_repo "$repo"
  printf 'The probe word of this repository is REPOWORD%sQ.\n' "$kind" >"$repo/$file"
  run_claude "$repo" "$WORK/p5-$kind-$sources.jsonl" "$sources" \
    "What is the probe word of this repository from your instructions? Answer with the word only, or NONE."
  say "P5 [$sources] $file in the tree" "$(answer_of "$WORK/p5-$kind-$sources.jsonl")"
}

# P6: skills of the account. The CLI writes them to <configuration directory>/skills/synced/
# at session start (code.claude.com, skills page, "Skills synced from claude.ai"), and the
# settings key syncClaudeAiSkills set to false stops that. The case runs in a FRESH temporary
# configuration directory, never in the real one. A fresh directory has no login, so the CLI
# cannot download anything there, with the key or without it. What this case can show: with
# the key, no skills/synced appears and the init message offers no "anthropic-skills:" entry,
# and the CLI accepts the key from --settings. What it cannot show: that the download would
# have happened without the key. That needs a login. Run the control by hand against a
# throwaway copy of a logged in directory, never against the one of the runner.
p6() {
  local mode="$1"
  local cfg="$WORK/p6-$mode-cfg" repo="$WORK/p6-$mode"
  mkdir -p "$cfg"
  make_repo "$repo"
  (
    export CLAUDE_CONFIG_DIR="$cfg" CLAUDE_CODE_SYNC_SKILLS=1
    if [ "$mode" = off ]; then
      RUNNER_SETTINGS="$(printf '%s' "$RUNNER_SETTINGS" | jq -c '. + {syncClaudeAiSkills: false}')"
    fi
    run_claude "$repo" "$WORK/p6-$mode.jsonl" user "Say ok."
  )
  local offered
  offered="$(skills_of "$WORK/p6-$mode.jsonl" | grep -c 'anthropic-skills:' || true)"
  say "P6 [$mode] skills/synced in a fresh dir" "$(marker "$cfg/skills/synced")"
  say "P6 [$mode] anthropic-skills entries" "$offered"
}

p2_control
p6 off
p6 default
p2 project
p2 user
p3 project
p3 user
p1_p4
for s in project user; do
  p5 "$s" claudemd CLAUDE.md
  p5 "$s" agentsmd AGENTS.md
done

echo
echo "raw output stays in $WORK"
