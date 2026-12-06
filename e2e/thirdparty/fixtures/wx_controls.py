"""Fixed-layout wxWidgets controls for kago's third-party suite."""
import sys
import wx

app = wx.App(False)
frame = wx.Frame(None, title='wxWidgets controls', size=(1024, 768))
panel = wx.Panel(frame)
entry = wx.TextCtrl(panel, pos=(20, 45), size=(650, 32))
text = wx.TextCtrl(panel, value='\n'.join(f'Line {i:02d}' for i in range(80)),
                   pos=(20, 110), size=(650, 440), style=wx.TE_MULTILINE)
status = wx.StaticText(panel, label='Ready', pos=(20, 580))
slider = wx.Slider(panel, value=20, pos=(20, 630), size=(650, 35))
bar = wx.MenuBar(); menu = wx.Menu(); menu.Append(100, 'About')
bar.Append(menu, '&File'); frame.SetMenuBar(bar)
frame.Bind(wx.EVT_MENU, lambda event: wx.MessageBox('wxWidgets dialog', 'Dialog', parent=frame), id=100)
buttons = [('Dialog', lambda event: wx.MessageBox('wxWidgets dialog', 'Dialog', parent=frame)),
           ('Second window', lambda event: open_second()),
           ('Delayed redraw', lambda event: wx.CallLater(300, status.SetLabel, 'Delayed redraw complete')),
           ('Animate', lambda event: animate(0))]
for index, (label, callback) in enumerate(buttons):
    button = wx.Button(panel, label=label, pos=(740, 45 + index * 65), size=(230, 40))
    button.Bind(wx.EVT_BUTTON, callback)
def open_second():
    # A label gives the second top-level visible content; an empty frame is uniform.
    second = wx.Frame(None, title='Second window', size=(400, 240))
    wx.StaticText(wx.Panel(second), label='Independent top-level', pos=(20, 20))
    second.Show()
def animate(n):
    slider.SetValue(n * 10)
    if n < 10:
        wx.CallLater(35, animate, n + 1)
    else:
        status.SetLabel('Animation complete')
frame.Show()
entry.SetFocus()
app.MainLoop()
