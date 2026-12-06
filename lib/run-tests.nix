# The script that runs a Go test command and fails when a test skipped or none passed: tests skip
# when a tool or variable is missing, so a check must not pass on skipped or zero tests.
command: ''
  set -o pipefail
  ${command} 2>&1 | tee "$TMPDIR/test.log"
  if grep -q -- '--- SKIP' "$TMPDIR/test.log"; then
    echo "error: a test was skipped" >&2
    exit 1
  fi
  if ! grep -q -- '--- PASS' "$TMPDIR/test.log"; then
    echo "error: no test ran" >&2
    exit 1
  fi
''
