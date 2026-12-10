"""Fixed-layout Tk controls for kago's cross-platform suite.

The same window opens on Linux, macOS and Windows: an entry with the focus,
a text area with 80 lines, three buttons and a status label. The caret does
not blink, so a screenshot does not depend on when it is taken.
"""
import tkinter as tk
from tkinter import messagebox

root = tk.Tk()
root.title('Tk controls')
root.geometry('640x480+40+40')
root.resizable(False, False)

entry = tk.Entry(root, insertofftime=0)
entry.place(x=20, y=20, width=400, height=30)
text = tk.Text(root, insertofftime=0, wrap='none')
text.insert('1.0', '\n'.join(f'Line {i:02d} word' for i in range(80)))
text.place(x=20, y=70, width=400, height=330)
status = tk.Label(root, text='Ready', anchor='w')
status.place(x=20, y=420, width=400, height=30)


def second_window():
    # A label gives the second top-level visible content; an empty one is uniform.
    window = tk.Toplevel(root)
    window.title('Second window')
    window.geometry('320x160+120+120')
    tk.Label(window, text='Independent top-level').place(x=20, y=20)
    # Tk on Windows leaves a new top-level behind the one that has the
    # focus; the other platforms bring it to the front on their own.
    window.focus_force()


buttons = [
    ('Dialog', lambda: messagebox.showinfo('Dialog', 'Tk dialog', parent=root)),
    ('Second window', second_window),
    ('Delayed redraw', lambda: root.after(300, status.config, {'text': 'Delayed redraw complete'})),
]
for index, (label, command) in enumerate(buttons):
    tk.Button(root, text=label, command=command).place(x=450, y=20 + index * 50, width=170, height=36)

entry.focus_force()
root.mainloop()
