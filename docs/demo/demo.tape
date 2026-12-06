# The README demo. Needs vhs, ttyd, ffmpeg, Docker Model Runner with
# ai/qwen3:4b-instruct-2507, and burrow on PATH. Record it with:
#   docs/demo/setup.sh && vhs docs/demo/demo.tape
Output docs/demo/demo.gif

Require burrow
Set Shell bash
Set FontSize 15
Set Width 1200
Set Height 900
Set Padding 20
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms
Set WaitTimeout 120s

Hide
Type "cd /tmp/burrow-demo/shop && export BURROW_HOME=/tmp/burrow-demo/home PS1='$ ' && clear"
Enter
Show

Type "burrow --doctor"
Sleep 400ms
Enter
Wait+Screen /Disk +models use/
Sleep 5s
Hide
Type "clear"
Enter
Show

Type "burrow -m qwen3"
Sleep 400ms
Enter
Wait /›/
Sleep 1s

Type "/sett"
Sleep 2s
Ctrl+U
Sleep 300ms

Type "/"
Sleep 400ms
Enter
Wait+Screen /enter submit/
Sleep 2s
Type "/eff"
Sleep 1s
Enter
Wait+Screen /Effort for/
Sleep 2500ms
Up
Sleep 500ms
Enter
Sleep 1500ms

Type "one line: how do I show the size of each folder here, biggest first?"
Sleep 400ms
Enter
Wait+Screen@150s /\d+\.\ds · \d+ tokens/
Sleep 3s

Type "/code Total skips the first item"
Sleep 400ms
Enter
Wait+Screen /Which file should/
Sleep 2s
Enter
Wait+Screen /after each \/code edit/
Sleep 1s
Left
Sleep 500ms
Enter
Wait+Screen@120s /apply\?/
Sleep 3s
Left
Sleep 500ms
Enter
Wait+Screen@120s /applied/
Sleep 4s

Type "/exit"
Enter
Sleep 1s
Hide
Type "clear"
Enter
Show

Type "burrow --tui -m qwen3"
Sleep 400ms
Enter
Wait+Screen /dashboard/
Sleep 2s
Type "name three uses for a Raspberry Pi, one line each"
Sleep 400ms
Enter
Wait+Screen@150s /\d+\.\ds · \d+ tokens/
Sleep 3s
Tab
Sleep 1500ms
Down
Sleep 1500ms
Escape
Sleep 1s
Type "/view NOTES.md"
Sleep 400ms
Enter
Wait+Screen /Shop notes/
Sleep 4s
Escape
Sleep 1s
Ctrl+D
Sleep 2s
