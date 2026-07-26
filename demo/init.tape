# README demo: one-command wiring, then the gate blocking a bad install.
# Record with:  bash demo/record.sh init   (or:  vhs demo/init.tape)

Output demo/init.gif

Set Shell "bash"
Set FontSize 18
Set Width 1200
Set Height 900
Set Padding 24
Set Theme "Catppuccin Mocha"

# --- hidden setup (see demo/init_setup.sh): throwaway $HOME, skip-pkgxray
#     config, and a scratch project with a hallucinated dep in package.json ---
Hide
Type "source demo/init_setup.sh" Enter
Type "clear" Enter
Show

Type "# One command wires slopgate into your agent — it finds its own path," Sleep 400ms Enter
Type "# backs up the old settings, and never touches keys it doesn't own:" Sleep 300ms Enter
Type "slopgate init" Sleep 500ms Enter
Sleep 3s

Type "" Enter
Type "# Now every npm install your agent runs is judged BEFORE the fetch." Sleep 400ms Enter
Sleep 900ms

Type "# A real package passes:" Sleep 300ms Enter
Type "slopgate check express >/dev/null && echo '  OK  express — real, allowed'" Sleep 400ms Enter
Sleep 1.8s

Type "" Enter
Type "# A hallucinated name — the kind an LLM invents — is stopped cold:" Sleep 300ms Enter
Type "slopgate check 'npm install gpt-commit-assistant' >/dev/null; echo '  BLOCKED  gpt-commit-assistant — no such package'" Sleep 400ms Enter
Sleep 2s

Type "" Enter
Type "# And a typosquat — one keystroke from a popular package — is caught:" Sleep 300ms Enter
Type "slopgate check reactt" Sleep 400ms Enter
Sleep 4.5s
