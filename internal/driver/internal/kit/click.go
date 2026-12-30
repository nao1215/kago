package kit

// ClickGap is the time, in milliseconds, between the presses of a
// multi-click on every system: well inside the double-click interval (500 ms
// by default), and long enough apart that Chromium counts the presses as one
// multi-click. Each driver applies it the way its system times events.
const ClickGap = 30
