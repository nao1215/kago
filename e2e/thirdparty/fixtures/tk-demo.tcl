# Load the installed, unmodified Tk widget demo and select one of its examples.
source /usr/share/tcltk/tk8.6/demos/widget
wm withdraw .
ttk::style theme use clam
option add *insertOffTime 0
set example [lindex $argv 0]
if {$example eq ""} {set example text}
if {"--cursor" in $argv} {option add *insertOffTime 300}
if {$example ni {entry1 text menu msgbox ttkprogress ttknote}} {error "unknown demo"}
source [file join $tk_demoDirectory ${example}.tcl]
# Geometry is in pixels; the installed text demo otherwise enables character-grid units.
if {$example eq "text"} {.text.text configure -setgrid 0}
foreach child [winfo children .] {
    if {[winfo toplevel $child] eq $child && $child ne "._iconWindow"} {
        wm geometry $child 1024x768+0+0
    }
}
# Position existing controls so the driver uses client coordinates, not Tk introspection.
if {$example eq "entry1"} {
    place .entry1.e1 -x 20 -y 45 -width 650 -height 32
    .entry1.e1 delete 0 end
    focus .entry1.e1
}
if {$example eq "text"} {
    place .text.text -x 20 -y 110 -width 650 -height 440
    place .text.buttons -x 740 -y 110 -width 230 -height 40
    place .text.buttons.code -x 0 -y 0 -width 230 -height 40
    focus .text.text
}
if {$example eq "msgbox"} {
    place .msgbox.buttons -x 740 -y 110 -width 230 -height 40
    place .msgbox.buttons.vars -x 0 -y 0 -width 230 -height 40
}
if {$example eq "ttkprogress"} {
    place .ttkprogress.f -x 20 -y 200 -width 950 -height 400
    place .ttkprogress.f.start -x 0 -y 0 -width 230 -height 40
    place .ttkprogress.f.p1 -x 0 -y 60 -width 650 -height 30
    place .ttkprogress.f.p2 -x 0 -y 110 -width 650 -height 30
    # Bound the installed widgets' animation and give both bars a repeatable endpoint.
    .ttkprogress.f.start configure -command {
        doBars start .ttkprogress.f.p1 .ttkprogress.f.p2
        after 350 {
            doBars stop .ttkprogress.f.p1 .ttkprogress.f.p2
            .ttkprogress.f.p1 configure -value 100
            .ttkprogress.f.p2 configure -value 0
        }
    }
}
# Core Tk does not install an edit context menu; expose its standard virtual actions.
if {$example in {entry1 text}} {
    set target [expr {$example eq "entry1" ? ".entry1.e1" : ".text.text"}]
    menu .$example.context -tearoff 0
    foreach action {Cut Copy Paste} {
        .$example.context add command -label $action -command [list event generate $target <<$action>>]
    }
    bind $target <Button-3> [list tk_popup .$example.context %X %Y]
}
