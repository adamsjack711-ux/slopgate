# Reproducible README demo. Record with:  bash demo/record.sh
# (or, if phantompkg is already built and on PATH:  vhs demo/phantompkg.tape)

Output demo/phantompkg.gif

Set Shell "bash"
Set FontSize 18
Set Width 1200
Set Height 800
Set Padding 24
Set Theme "Catppuccin Mocha"

# --- hidden setup (see demo/setup.sh): existence/freshness-only config, plus a
#     scratch project whose package.json hides a hallucinated dependency ---
Hide
Type "source demo/setup.sh" Enter
Type "clear" Enter
Show

Type "# phantompkg sits in front of your AI agent's npm installs." Sleep 500ms Enter
Sleep 1s

Type "# a real package passes:" Sleep 400ms Enter
Type "phantompkg check express >/dev/null && echo '  OK  express — real, allowed'" Sleep 500ms Enter
Sleep 2.2s

Type "" Enter
Type "# a hallucinated one — the kind an LLM invents — is stopped cold:" Sleep 400ms Enter
Type "phantompkg check gpt-commit-assistant" Sleep 500ms Enter
Sleep 4s

Type "" Enter
Type "# even hidden in package.json, a bare install is vetted dep-by-dep:" Sleep 400ms Enter
Type "phantompkg check 'npm install' >/dev/null; echo '  BLOCKED  package.json names a package that does not exist'" Sleep 500ms Enter
Sleep 4s
