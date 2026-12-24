# Written by Beech. It is the shell prefix of Claude Code: it gets one command, and runs it once.
# Beech replaces each change here.

# A call of the Bash tool goes to the shell that Claude Code takes without a prefix.
case $1 in
'source '*/shell-snapshots/*)
	case ${SHELL-} in
	/*/bash | /*/zsh)
		if [ -f "$SHELL" ] && [ -x "$SHELL" ]; then exec "$SHELL" -c "$1"; fi
		;;
	esac
	exec /bin/sh -c "$1"
	;;
esac
[ -n "${CLAUDE_PROJECT_DIR-}" ] || exec /bin/sh -c "$1"

# Beech gets the command on standard input, and a limit ends a Beech that does not answer.
beech_ask() {
	printf '%s' "$1" | {
		exec 4<&0
		BEECH_HOME=$beech_home "$beech_program" wrap-plan <&4 4<&- 2>/dev/null &
		beech_plan=$!
		(
			trap 'kill "$beech_sleep" 2>/dev/null; exit' TERM
			/bin/sleep "$beech_limit" &
			beech_sleep=$!
			wait "$beech_sleep"
			kill -9 "$beech_plan"
		) </dev/null >/dev/null 2>&1 4<&- &
		beech_watch=$!
		wait "$beech_plan"
		beech_status=$?
		kill "$beech_watch" 2>/dev/null
		exit "$beech_status"
	}
}
beech_answer=$(beech_ask "$1" 2>/dev/null) || exec /bin/sh -c "$1"

# The answer is read as text and never run, but for the command itself.
beech_line='
'
beech_end=${beech_line}'beech-wrap end'
case $beech_answer in
'config '*"$beech_end") ;;
*) exec /bin/sh -c "$1" ;;
esac
beech_rest=${beech_answer%"$beech_end"}
beech_config=${beech_rest%%"$beech_line"*}
beech_rest=${beech_rest#"$beech_config"}
beech_rest=${beech_rest#"$beech_line"}
beech_config=${beech_config#'config '}
beech_folder=
case $beech_rest in
'home '*)
	beech_folder=${beech_rest%%"$beech_line"*}
	beech_rest=${beech_rest#"$beech_folder"}
	beech_rest=${beech_rest#"$beech_line"}
	beech_folder=${beech_folder#'home '}
	;;
esac
case $beech_rest in
'') beech_command=$1 ;;
'command '*) beech_command=${beech_rest#'command '} ;;
*) exec /bin/sh -c "$1" ;;
esac
export CLAUDE_CONFIG_DIR="$beech_config"
if [ -n "$beech_folder" ]; then export HOME="$beech_folder"; fi
exec /bin/sh -c "$beech_command"
