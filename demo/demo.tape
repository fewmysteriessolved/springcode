# README demo. Render with demo/record.sh, which starts the scripted model
# (demo/mockmodel) and sets DEMO_WORK.

Output docs/demo.gif

Require git
Set Shell "zsh"
Set FontFamily "Menlo"
Set FontSize 16
Set Width 1600
Set Height 900
Set Padding 24
Set Margin 32
Set MarginFill "#d9774c"
Set WindowBar Colorful
Set BorderRadius 10
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms
Set Framerate 30

Hide
Type `export GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)" PATH="$DEMO_WORK:$PATH" SPRINGCODE_CONFIG="$PWD/demo/springcode.jsonc" XDG_DATA_HOME="$DEMO_WORK/data" HOME="$DEMO_WORK/home" PS1="%F{8}~/greet%f %F{208}❯%f "` Enter
Type `cd "$DEMO_WORK/home/greet" && clear` Enter
Sleep 500ms
Show

Type "spring" Sleep 300ms Enter
Sleep 2s

Type "the tests fail since the last change, find out why and fix it" Sleep 500ms Enter
Sleep 3.5s

# approve the edit
Sleep 1.5s
Type "y"
Sleep 2s

# approve go test
Sleep 1s
Type "y"
Sleep 4s

# open the folded rows: the reads and the model's reasoning
Type "/expand" Sleep 400ms Enter
Sleep 3s
