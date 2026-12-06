"""Keep a launched parent alive to expose child-window discovery limitations."""
import argparse
import os
import subprocess
import sys

parser = argparse.ArgumentParser()
parser.add_argument('--child', action='store_true', required=True)
parser.add_argument('--splash', choices=['GTK4', 'GTK3', 'Qt6', 'Tk', 'wxWidgets', 'Swing', 'SDL2', 'Rust-winit'])
parser.add_argument('command', nargs=argparse.REMAINDER)
args = parser.parse_args()
command = args.command
if command and command[0] == '--':
    command = command[1:]
if not command:
    parser.error('a child command is required')
if args.splash:
    # The toolkit-specific splash remains in the launched PID. Its replacement
    # belongs to the child and is expected to expose the current driver limit.
    if args.splash in ('GTK4', 'GTK3'):
        import gi
        gi.require_version('Gtk', '4.0' if args.splash == 'GTK4' else '3.0')
        from gi.repository import Gtk, GLib
        app = Gtk.Application(application_id='org.kago.StartupProbe')
        def activate(application):
            window = Gtk.ApplicationWindow(application=application, title='Startup splash')
            window.set_default_size(1024, 768)
            label = Gtk.Label(label='Starting the installed widget demo')
            if args.splash == 'GTK4': window.set_child(label)
            else: window.add(label); label.show()
            window.present()
            GLib.timeout_add(1500, lambda: (window.close(), application.quit(), False)[-1])
        app.connect('activate', activate); app.run([])
    elif args.splash == 'Tk':
        import tkinter as tk
        window = tk.Tk(); window.geometry('1024x768+0+0'); window.title('Startup splash')
        tk.Label(window, text='Starting the Tk widget demo').pack()
        window.after(1500, window.destroy); window.mainloop()
    elif args.splash == 'wxWidgets':
        import wx
        app = wx.App(False); frame = wx.Frame(None, title='Startup splash', size=(1024, 768))
        wx.StaticText(frame, label='Starting wxWidgets'); frame.Show()
        wx.CallLater(1500, frame.Close); app.MainLoop()
    else:
        # These toolkits use their own compiled splash executable.
        splash = {'Qt6': ['../../bin/thirdparty/qt6-probe'],
                  'Swing': ['java', '-cp', '../../bin/thirdparty', 'SwingSplash'],
                  'SDL2': ['../../bin/thirdparty/sdl2', '--splash'],
                  'Rust-winit': ['../../bin/thirdparty/rust/release/kago-egui-demo', '--splash']}[args.splash]
        subprocess.run(splash, check=True)
child = subprocess.Popen(command)
try:
    raise SystemExit(child.wait())
finally:
    if child.poll() is None:
        child.terminate()
        child.wait(timeout=10)
