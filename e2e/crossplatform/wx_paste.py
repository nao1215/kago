"""Prints what the clipboard holds at each paste, for kago's clipboard steps.

Ctrl+V (Command+V on macOS) prints one line that names the text, the size and
a pixel of the picture, or the files. "c" copies text itself, so a scenario can
copy again over the application's own copy.
"""
import os

import wx

app = wx.App(False)
frame = wx.Frame(None, title='wxWidgets paste', pos=(40, 40),
                 style=wx.DEFAULT_FRAME_STYLE & ~(wx.RESIZE_BORDER | wx.MAXIMIZE_BOX))
frame.SetClientSize((320, 240))
panel = wx.Panel(frame, style=wx.WANTS_CHARS)
wx.StaticText(panel, label='Paste here', pos=(20, 20))
count = 0


def held():
    """What the clipboard holds, the most telling format first."""
    clipboard = wx.TheClipboard
    if clipboard.IsSupported(wx.DataFormat(wx.DF_FILENAME)):
        files = wx.FileDataObject()
        clipboard.GetData(files)
        return 'files ' + ' '.join(os.path.basename(f) + ('' if os.path.exists(f) else ' (gone)')
                                   for f in files.GetFilenames())
    if clipboard.IsSupported(wx.DataFormat(wx.DF_BITMAP)):
        bitmap = wx.BitmapDataObject()
        clipboard.GetData(bitmap)
        image = bitmap.GetBitmap().ConvertToImage()
        w, h = image.GetSize()
        first, last = ((image.GetRed(x, y), image.GetGreen(x, y), image.GetBlue(x, y))
                       for x, y in ((0, 0), (w - 1, h - 1)))
        return f'picture {w}x{h} {first} {last}'
    text = wx.TextDataObject()
    return 'text ' + text.GetText() if clipboard.GetData(text) else 'nothing'


def on_key(event):
    global count
    if event.GetKeyCode() == ord('V') and event.CmdDown():
        if not wx.TheClipboard.Open():
            print('the clipboard does not open', flush=True)
            return
        count += 1
        print(f'paste {count}: {held()}.', flush=True)
        wx.TheClipboard.Close()
    elif event.GetKeyCode() == ord('C') and wx.TheClipboard.Open():
        wx.TheClipboard.SetData(wx.TextDataObject('its own'))
        wx.TheClipboard.Close()
        print('copied.', flush=True)


panel.Bind(wx.EVT_KEY_DOWN, on_key)
frame.Show()
frame.Raise()
panel.SetFocus()
app.MainLoop()
