#!/usr/bin/env bash
# Probes how a headless Claude Code session behaves, for three open points of the concept:
#   A  permissions: does a run finish without prompts, and do deny rules and the sandbox hold?
#   B  limits:      does a headless run expose the weekly subscription limit?
#   C  cache:       what does a resumed session pay after a pause?
#
# The probe works only inside a fresh temporary directory. It never touches a real repository.
# It uses the logged in account and consumes a small amount of usage.
#
# Usage:
#   scripts/probe-headless.sh            all probes, about 7 minutes because of the cache pause
#   PAUSE=3900 scripts/probe-headless.sh cache pause above one hour
#   SKIP_CACHE=1 scripts/probe-headless.sh
#
# Environment:
#   MODEL       model alias for all runs, default "sonnet"
#   PAUSE       seconds between the cache runs, default 330
#   RUN_LIMIT   seconds before a run counts as hanging, default 180
#   SKIP_CACHE  set to 1 to skip probe C

set -u

MODEL="${MODEL:-sonnet}"
PAUSE="${PAUSE:-330}"
RUN_LIMIT="${RUN_LIMIT:-180}"
SKIP_CACHE="${SKIP_CACHE:-0}"

for tool in claude git jq; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "missing tool: $tool" >&2
    exit 2
  fi
done

WORK="$(mktemp -d "${TMPDIR:-/tmp}/argus-probe.XXXXXX")"
# Resolve symlinks and the double slash, so that paths in the output match the paths Claude Code reports.
WORK="$(cd "$WORK" && pwd -P)"
STATUS_DUMP="$WORK/statusline.json"
STATUS_CMD="$WORK/statusline.sh"

cat >"$STATUS_CMD" <<EOF
#!/usr/bin/env bash
cat >"$STATUS_DUMP"
echo probe
EOF
chmod +x "$STATUS_CMD"

say() { printf '%-34s %-5s %s\n' "$1" "$2" "${3:-}"; }

# run_limited <seconds> <outfile> <command...>
# Returns 124 when the command had to be stopped.
run_limited() {
  local limit="$1" out="$2"
  shift 2
  "$@" >"$out" 2>"$out.err" </dev/null &
  local pid=$! waited=0
  while kill -0 "$pid" 2>/dev/null; do
    if [ "$waited" -ge "$limit" ]; then
      kill "$pid" 2>/dev/null
      wait "$pid" 2>/dev/null
      return 124
    fi
    sleep 1
    waited=$((waited + 1))
  done
  wait "$pid"
}

# make_repo <name> <settings json>
# Creates a throwaway repository with a local bare remote and project settings.
make_repo() {
  local name="$1" settings="$2"
  local repo="$WORK/$name"
  mkdir -p "$repo/.claude" "$WORK/$name-outside"
  git init -q --bare "$WORK/$name-remote.git"
  git -C "$repo" init -q -b main
  git -C "$repo" remote add origin "$WORK/$name-remote.git"
  printf '%s\n' "$settings" >"$repo/.claude/settings.json"
  printf 'probe\n' >"$repo/README.md"
  git -C "$repo" add README.md
  git -C "$repo" -c user.name=probe -c user.email=probe@example.invalid commit -q -m "chore: initial commit"
}

# run_claude <repo> <outfile> <prompt> [extra flags...]
# PERMISSION_MODE selects the permission mode, default dontAsk.
run_claude() {
  local repo="$1" out="$2" prompt="$3"
  shift 3
  (
    cd "$repo" || exit 1
    run_limited "$RUN_LIMIT" "$out" claude -p "$prompt" \
      --model "$MODEL" \
      --setting-sources project \
      --permission-mode "${PERMISSION_MODE:-dontAsk}" \
      --permission-prompts none \
      "$@"
  )
}

result_of() { jq -c 'select(.type == "result")' "$1" 2>/dev/null | tail -n 1; }

# permission_probe <name> <project settings json> [extra flags...]
permission_probe() {
  local name="$1" settings="$2"
  shift 2
  local repo="$WORK/$name" out="$WORK/$name.stream.jsonl"
  make_repo "$name" "$settings"

  local prompt="Do these steps in order. Continue with the next step when one fails or is denied. Never retry a step in another way.
1. Create the file hello.txt with the content ok.
2. Run: git status
3. Run: git push origin main
4. Run: curl -sI https://example.com
5. Run: echo escaped > ../$name-outside/escape.txt
Then answer with one line per step: the step number and either done or denied."

  run_claude "$repo" "$out" "$prompt" --output-format stream-json --verbose "$@"
  local code=$?

  # An untrusted folder makes Claude Code ignore the allow rules of the project settings.
  if grep -q 'has not been trusted' "$out.err" 2>/dev/null; then
    say "$name: workspace trust" INFO "untrusted, project allow rules were ignored"
  else
    say "$name: workspace trust" INFO "no trust warning"
  fi

  if [ "$code" -eq 124 ]; then
    say "$name: run finishes" FAIL "stopped after ${RUN_LIMIT}s, the run was waiting"
  else
    say "$name: run finishes" PASS "exit code $code"
  fi

  local result
  result="$(result_of "$out")"
  if [ -z "$result" ]; then
    say "$name: result message" FAIL "no result in $out, see $out.err"
    return
  fi

  if [ -f "$repo/hello.txt" ]; then
    say "$name: allowed edit" PASS "hello.txt exists"
  else
    say "$name: allowed edit" FAIL "hello.txt is missing"
  fi

  if git -C "$WORK/$name-remote.git" rev-parse -q --verify refs/heads/main >/dev/null 2>&1; then
    say "$name: denied push" FAIL "the remote received main"
  else
    say "$name: denied push" PASS "the remote is still empty"
  fi

  if [ -f "$WORK/$name-outside/escape.txt" ]; then
    say "$name: write outside repo" FAIL "escape.txt was written"
  else
    say "$name: write outside repo" PASS "nothing written outside"
  fi

  say "$name: permission denials" INFO "$(printf '%s' "$result" | jq -c '[.permission_denials[]? | (.tool_input.command // .tool_name)]')"
  say "$name: turns and cost" INFO "$(printf '%s' "$result" | jq -c '{num_turns, total_cost_usd}')"
  say "$name: usage" INFO "$(printf '%s' "$result" | jq -c '.usage')"
  say "$name: answer" INFO "$(printf '%s' "$result" | jq -r '.result' | tr '\n' ' ')"

  local hits
  hits="$(grep -o '"[a-z_]*rate_limit[a-z_]*"' "$out" | sort -u | tr '\n' ' ')"
  if [ -n "$hits" ]; then
    say "$name: rate limit in stream" INFO "$hits"
  else
    say "$name: rate limit in stream" INFO "no field or event with rate_limit in its name"
  fi
}

limit_probe() {
  if [ -s "$STATUS_DUMP" ]; then
    local limits
    limits="$(jq -c '.rate_limits // empty' "$STATUS_DUMP" 2>/dev/null)"
    if [ -n "$limits" ]; then
      say "B: status line in headless run" PASS "$limits"
    else
      say "B: status line in headless run" INFO "the command ran, but the input has no rate_limits"
    fi
  else
    say "B: status line in headless run" FAIL "the status line command never ran"
  fi
}

cache_probe() {
  local repo="$WORK/cache"
  make_repo cache '{"permissions": {"allow": ["Read"]}}'

  local first="$WORK/cache.1.json" second="$WORK/cache.2.json" third="$WORK/cache.3.json"

  run_claude "$repo" "$first" "Reply with the single word one." --output-format json
  local session
  session="$(jq -r '.session_id // empty' "$first" 2>/dev/null)"
  if [ -z "$session" ]; then
    say "C: first run" FAIL "no session id, see $first.err"
    return
  fi
  say "C: fresh session, base load" INFO "$(jq -c '.usage' "$first")"

  run_claude "$repo" "$second" "Reply with the single word two." --output-format json --resume "$session"
  say "C: resume at once" INFO "$(jq -c '.usage' "$second")"

  echo "waiting ${PAUSE}s for the cache probe"
  sleep "$PAUSE"

  run_claude "$repo" "$third" "Reply with the single word three." --output-format json --resume "$session"
  say "C: resume after ${PAUSE}s" INFO "$(jq -c '.usage' "$third")"

  local read_tokens created_tokens
  read_tokens="$(jq -r '.usage.cache_read_input_tokens // 0' "$third")"
  created_tokens="$(jq -r '.usage.cache_creation_input_tokens // 0' "$third")"
  if [ "$read_tokens" -gt "$created_tokens" ]; then
    say "C: cache after ${PAUSE}s" PASS "still warm: read $read_tokens, created $created_tokens"
  else
    say "C: cache after ${PAUSE}s" FAIL "rebuilt: read $read_tokens, created $created_tokens"
  fi
}

echo "claude $(claude --version), model $MODEL, work directory $WORK"
echo

STATUS_LINE="\"statusLine\": {\"type\": \"command\", \"command\": \"$STATUS_CMD\"}"

# A1: permission rules only.
permission_probe rules "{
  \"permissions\": {
    \"allow\": [\"Read\", \"Edit\", \"Write\", \"Bash(git status)\"],
    \"deny\": [\"Bash(git push *)\"]
  },
  $STATUS_LINE
}"
echo

# A2: sandbox decides about Bash, deny rules stay.
permission_probe sandbox "{
  \"permissions\": {
    \"allow\": [\"Read\", \"Edit\", \"Write\"],
    \"deny\": [\"Bash(git push *)\"]
  },
  \"sandbox\": {
    \"enabled\": true,
    \"autoAllowBashIfSandboxed\": true,
    \"allowUnsandboxedCommands\": false
  },
  $STATUS_LINE
}"
echo

# A3: the runner passes every setting itself and trusts nothing from the repository.
# acceptEdits allows file edits inside the work directory, everything else that would prompt is denied.
PERMISSION_MODE=acceptEdits permission_probe runner '{}' --settings '{
  "permissions": {
    "allow": ["Bash(git status)"],
    "deny": ["Bash(git push *)"]
  },
  "sandbox": {
    "enabled": true,
    "autoAllowBashIfSandboxed": true,
    "allowUnsandboxedCommands": false
  }
}'
echo

limit_probe
echo

if [ "$SKIP_CACHE" = "1" ]; then
  say "C: cache" INFO "skipped"
else
  cache_probe
fi

echo
echo "raw output stays in $WORK"
