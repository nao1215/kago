"""A responsive wxPython list. KAGO_RESET_SCROLL simulates losing its place."""
import os

import wx


class Results(wx.Panel):
    row_height = 48

    def __init__(self, frame):
        super().__init__(frame, size=frame.GetClientSize())
        self.entry = wx.TextCtrl(self)
        self.listing = wx.Panel(self, style=wx.WANTS_CHARS)
        self.listing.SetBackgroundStyle(wx.BG_STYLE_PAINT)
        self.selected = None
        self.first = 0
        self.detail = False

        self.Bind(wx.EVT_SIZE, self.layout)
        self.entry.Bind(wx.EVT_TEXT, lambda _: self.listing.Refresh())
        self.listing.Bind(wx.EVT_PAINT, self.paint)
        self.listing.Bind(wx.EVT_LEFT_DOWN, self.select)
        self.listing.Bind(wx.EVT_MOUSEWHEEL, self.scroll)
        frame.Bind(wx.EVT_CHAR_HOOK, self.navigate)
        # A frame may already have its final size before the first paint.
        self.SendSizeEvent()

    def rect(self, x, y, width, height):
        return wx.Rect(self.FromDIP(wx.Point(x, y)), self.FromDIP(wx.Size(width, height)))

    def layout(self, event):
        width, height = self.ToDIP(self.GetClientSize())
        self.entry.SetSize(self.rect(16, 12, width - 32, 36))
        self.listing.SetSize(self.rect(0, 60, width, height - 60))
        self.columns = 2 if width >= 600 else 1
        self.cell = width // self.columns
        self.listing.Refresh()
        print(f'size {width}x{height} query {self.entry.Value} selected {self.selected}', flush=True)
        event.Skip()

    def paint(self, _event):
        dc = wx.AutoBufferedPaintDC(self.listing)
        dc.SetBackground(wx.Brush('white'))
        dc.Clear()
        dc.SetPen(wx.TRANSPARENT_PEN)
        dc.SetTextForeground('black')
        if self.detail:
            dc.DrawText(f'Details for {self.entry.Value} {self.selected}', self.FromDIP(wx.Point(24, 24)))
            print(f'detail {self.selected}', flush=True)
            return
        height = self.ToDIP(self.listing.GetClientSize()).height
        for row in range(height // self.row_height + 1):
            for col in range(self.columns):
                item = self.first + row * self.columns + col + 1
                x, y = self.cell * col, self.row_height * row
                dc.SetBrush(wx.Brush('#72C9FA' if item == self.selected else '#E1EBF2'))
                dc.DrawRectangle(self.rect(x + 8, y + 3, self.cell - 16, self.row_height - 6))
                dc.DrawText(f'{self.entry.Value} {item}', self.FromDIP(wx.Point(x + 20, y + 12)))

    def select(self, event):
        self.listing.SetFocus()
        x, y = self.ToDIP(event.GetPosition())
        self.selected = self.first + (y // self.row_height) * self.columns + x // self.cell + 1
        print(f'selected {self.entry.Value} {self.selected}', flush=True)
        self.listing.Refresh()

    def scroll(self, event):
        self.first = max(0, self.first + (self.columns if event.GetWheelRotation() < 0 else -self.columns))
        print(f'scrolled to {self.first + 1}', flush=True)
        self.listing.Refresh()

    def navigate(self, event):
        if event.GetKeyCode() == wx.WXK_RETURN and self.selected is not None:
            self.detail = True
        elif event.GetKeyCode() == wx.WXK_ESCAPE and self.detail:
            self.detail = False
            if os.environ.get('KAGO_RESET_SCROLL') == '1':
                self.first = 0
            print('closed detail', flush=True)
        else:
            event.Skip()
            return
        self.listing.Refresh()


app = wx.App(False)
# On Wayland a GTK title bar is part of the surface that sway measures.
style = wx.RESIZE_BORDER if wx.Platform == '__WXGTK__' else wx.DEFAULT_FRAME_STYLE
window = wx.Frame(None, title='Search results', style=style)
window.SetClientSize(window.FromDIP(wx.Size(800, 600)))
results = Results(window)
window.Show()
window.Raise()
app.MainLoop()
