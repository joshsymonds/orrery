# VHS tape for docs/img/tree.png, driven by `just tui-shots`.
#
# The recipe builds the Vada client as bin/orrery in the VHS working
# directory. Run that build against the private tmux server started by
# docs/tui/fixture.sh, even if another vada is on PATH. The command is
# typed hidden and `clear` removes the prompt, so the frame holds only the
# tree. Output lands in the recipe's temporary directory, which is the working
# directory VHS runs from, so the gif never enters the repository.
Output tree.gif
Output tree.txt
Set FontFamily "Maple Mono NF"
Set FontSize 14
Set Theme "Catppuccin Mocha"
Set Width 1000
Set Height 540
Set Padding 12
Hide
Type "clear && ./bin/orrery -S /tmp/orrery-tui-shots/tmux.sock tree --client /dev/pts/99"
Enter
Show
Sleep 3s
