#!/bin/sh
# Sentry supervisor start script (Linux / macOS / Docker ENTRYPOINT)
#
# Usage:
#   ./start.sh                       run in the foreground (Ctrl-C to stop)
#   nohup ./start.sh >sentry.log 2>&1 &   run persistently in the background
#   ./start.sh -addr :9000           extra flags are passed through to sentry verbatim
#
# It does just one thing: run sentry, and after the process exits, decide whether to relaunch based on the exit code.
#
#   0      user stopped normally   -> exit the loop
#   75     program requested restart -> relaunch immediately (the page clicked "one-click update" or "roll back")
#   other  crash                   -> relaunch after a backoff (1->2->4… up to 60 seconds)
#
# Deliberately no downloading, SHA256 verification, or binary swapping here: that logic would need two copies across sh and bat,
# and it's exactly the part that must never go wrong — once an unrunnable binary is swapped in, this script would faithfully
# relaunch it over and over, leaving the user to rescue it by hand on the machine. So verification/swapping all stays in Go (the selfupdate package),
# done by sentry itself at startup, keeping the script foolproof.
set -u

cd "$(dirname "$0")" || exit 1

BIN=./sentry
[ -x "$BIN" ] || { echo "[sentry] executable $BIN not found" >&2; exit 1; }

RESTART_CODE=75
MAX_DELAY=60

child=0
stopping=0

# Forward the stop signal to the sentry binary itself.
#
# Under Docker this is required: docker stop sends SIGTERM only to PID 1 (this script),
# not to child processes. Without forwarding, sentry never receives the signal, can't shut down gracefully, and is
# hard-killed by SIGKILL after 10 seconds, cutting off running tasks mid-way.
forward() {
	stopping=1
	if [ "$child" -ne 0 ]; then
		kill -TERM "$child" 2>/dev/null || true
	fi
}
trap forward INT TERM

delay=1
while :; do
	"$BIN" "$@" &
	child=$!

	# A signal interrupts wait and makes it return >128. At this point the child is actually still shutting down gracefully,
	# so we must wait once more to get its real exit code.
	wait "$child"
	code=$?
	if [ "$code" -gt 128 ]; then
		wait "$child"
		code=$?
	fi
	child=0

	if [ "$stopping" -eq 1 ]; then
		echo "[sentry] stopped"
		exit 0
	fi

	case "$code" in
		0)
			echo "[sentry] exited normally"
			exit 0
			;;
		"$RESTART_CODE")
			# Update/rollback is ready: after relaunch, sentry completes the swap at startup (see selfupdate.Bootstrap).
			echo "[sentry] restart requested (applying the new version)…"
			delay=1
			;;
		*)
			echo "[sentry] abnormal exit (code=$code), restarting in ${delay}s" >&2
			sleep "$delay"
			delay=$((delay * 2))
			[ "$delay" -gt "$MAX_DELAY" ] && delay=$MAX_DELAY
			;;
	esac
done
