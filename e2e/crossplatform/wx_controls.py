"""Fixed-layout wxWidgets controls for kago's cross-platform suite.

The same window opens on Linux (GTK), macOS (Cocoa) and Windows (Win32),
each with the platform's own native controls: an entry with the focus, a
text area with 80 lines, three buttons and a status label. The caret's
blinking is turned off where the platform allows it per process; the
workflow turns it off for the desktop elsewhere.
"""
import sys

import wx

if sys.platform == 'win32':
    import ctypes
    # INFINITE: the caret stays on. The setting belongs to the runner's
    # desktop session, which only this suite uses.
    ctypes.windll.user32.SetCaretBlinkTime(0xFFFFFFFF)

app = wx.App(False)
frame = wx.Frame(None, title='wxWidgets controls', pos=(40, 40),
                 style=wx.DEFAULT_FRAME_STYLE & ~(wx.RESIZE_BORDER | wx.MAXIMIZE_BOX))
frame.SetClientSize((640, 480))
panel = wx.Panel(frame)
entry = wx.TextCtrl(panel, pos=(20, 20), size=(400, 30))
text = wx.TextCtrl(panel, value='\n'.join(f'Line {i:02d} word' for i in range(80)),
                   pos=(20, 70), size=(400, 330), style=wx.TE_MULTILINE | wx.TE_DONTWRAP)
status = wx.StaticText(panel, label='Ready', pos=(20, 425), size=(400, 30))


def second_window(_event):
    # A label gives the second top-level visible content; an empty frame is uniform.
    window = wx.Frame(None, title='Second window', pos=(120, 120))
    window.SetClientSize((320, 160))
    wx.StaticText(wx.Panel(window), label='Independent top-level', pos=(20, 20))
    window.Show()


buttons = [
    ('Dialog', lambda _event: wx.MessageBox('wxWidgets dialog', 'Dialog', parent=frame)),
    ('Second window', second_window),
    ('Delayed redraw', lambda _event: wx.CallLater(300, status.SetLabel, 'Delayed redraw complete')),
]
for index, (label, callback) in enumerate(buttons):
    button = wx.Button(panel, label=label, pos=(450, 20 + index * 50), size=(170, 36))
    button.Bind(wx.EVT_BUTTON, callback)

frame.Show()
frame.Raise()
entry.SetFocus()
app.MainLoop()
