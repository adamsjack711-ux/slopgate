# Reproducible README demo. Record with:  bash demo/record.sh
# (or, if slopgate is already built and on PATH:  vhs demo/slopgate.tape)

Output demo/slopgate.gif

Set Shell "bash"
Set FontSize 18
Set Width 1200
Set Height 840
Set Padding 24
Set Theme "Catppuccin Mocha"

# --- hidden setup (see demo/setup.sh): existence/freshness-only config, plus a
#     scratch project whose package.json hides a hallucinated dependency ---
Hide
Type "source demo/setup.sh" Enter
Type "clear" Enter
Show

Type "# slopgate sits in front of your AI agent's npm installs." Sleep 500ms Enter
Sleep 900ms

Type "# a real package passes:" Sleep 300ms Enter
Type "slopgate check express >/dev/null && echo '  OK  express — real, allowed'" Sleep 400ms Enter
Sleep 1.8s

Type "" Enter
Type "# a hallucinated name — the kind an LLM invents — is stopped:" Sleep 300ms Enter
Type "slopgate check gpt-commit-assistant >/dev/null; echo '  BLOCKED  gpt-commit-assistant — no such package'" Sleep 400ms Enter
Sleep 2s

Type "" Enter
Type "# and a typosquat — one keystroke from a popular package — is caught:" Sleep 300ms Enter
Type "slopgate check reactt" Sleep 400ms Enter
Sleep 4.5s
