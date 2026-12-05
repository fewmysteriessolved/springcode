# README demo. Render with demo/record.sh, which starts the scripted model
# (demo/mockmodel) and sets DEMO_WORK, then shrinks the GIF with gifsicle.

Output docs/demo.gif

Require git
Set Shell "zsh"
Set FontFamily "Menlo"
Set FontSize 14
Set Width 1280
Set Height 720
Set Padding 16
Set Margin 20
Set MarginFill "#d9774c"
Set WindowBar Colorful
Set BorderRadius 10
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms
Set Framerate 15

Hide
Type `export GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)" PATH="$DEMO_WORK:$PATH" SPRINGCODE_CONFIG="$DEMO_WORK/springcode.jsonc" XDG_DATA_HOME="$DEMO_WORK/data" HOME="$DEMO_WORK/home" PS1="%F{8}~/greet%f %F{208}❯%f "` Enter
Type `cd "$DEMO_WORK/home/greet" && clear` Enter
Sleep 500ms
Show

Type "spring" Sleep 300ms Enter
Sleep 2s

Type "the tests fail since the last change, find out why and fix it" Sleep 500ms Enter

# AUTO mode runs the read, edit and go test without asking; the final answer
# shows the rendered markdown: a highlighted code block and a list.
Sleep 12s
