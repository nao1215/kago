# The terminal half of doc/img/demo.webp. record.sh runs it in /tmp/kago-demo,
# where it has put bin/kago and doc/demo/; see doc/demo/README.md.
Output "/tmp/kago-demo/rec/terminal.mp4"

Set Shell bash
Set FontSize 22
Set Width 1160
Set Height 540
Set Padding 24
Set CursorBlink false
Set Framerate 30
Set TypingSpeed 60ms
Set Theme "Catppuccin Mocha"

# kago puts its private display under TMPDIR, where record.sh finds it, and
# its compositor takes the blank pointer record.sh makes.
# PS0 and PROMPT_COMMAND write down when the command starts and when the
# prompt returns, which is how record.sh lines this up with the window.
Hide
Type "export TMPDIR=/tmp/kago-demo/rt PATH=$PWD/bin:$PATH PS1='$ '"
Enter
Type "export XCURSOR_PATH=/tmp/kago-demo/cursors XCURSOR_THEME=blank"
Enter
Type "PS0='$(date +%s.%N > /tmp/kago-demo/rec/started)' PROMPT_COMMAND='date +%s.%N > /tmp/kago-demo/rec/finished'"
Enter
Type "clear"
Enter
Sleep 500ms
Show

Sleep 800ms
Type "kago run --parallel 4 doc/demo/rosier.kago.yaml"
Sleep 600ms
Enter
Wait+Screen@60s /(PASSED|FAILED)  [0-9]+ scenario/
Sleep 3s
