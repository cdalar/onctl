// ssh on a box, in the page: the boxes service's own terminal, the one
// boxctl.io's dashboard opens. cmd/browser_js.go mints a single-use
// ticket with the personal token and hands the WebSocket URL
// (/ws/terminal/{id}?ticket=…&persist=1) to
// globalThis.onctlTerminal.open(url, input, done); the terminal is the
// shell's until it calls done(err): on Ctrl-], or when the shell exits and
// the service closes the socket. input, when there is any, is typed into
// the shell once the socket opens: a local LLM session's command.
//
// The protocol is the dashboard's: the shell's output comes in binary
// messages, what's typed goes up as it is, and a resize is 0x01 followed
// by {"cols","rows"} as JSON.

const DETACH = "\x1d"; // Ctrl-], as on a demo VM
let current = null; // { ws, done }

export function attached() {
  return current !== null;
}

export function input(data) {
  const c = current;
  if (!c) return;
  const i = data.indexOf(DETACH);
  if (i >= 0) {
    if (i > 0) send(c, data.slice(0, i));
    finish(c, "");
    return;
  }
  send(c, data);
}

export function resize(cols, rows) {
  if (current) send(current, "\x01" + JSON.stringify({ cols, rows }));
}

export function open(term, url, done, input = "") {
  const ws = new WebSocket(url);
  ws.binaryType = "arraybuffer";
  const c = { ws, done, term, opened: false };
  current = c;
  term.write("\r\n\x1b[1mConnecting to the box\x1b[0m through boxctl.io… \x1b[1mCtrl-]\x1b[0m takes you back to onctl and leaves it running; \x1b[1mexit\x1b[0m ends it.\r\n\r\n");
  ws.addEventListener("open", () => {
    c.opened = true;
    resize(term.cols, term.rows);
    if (input) send(c, input);
  });
  ws.addEventListener("message", (ev) => {
    if (current === c) term.write(typeof ev.data === "string" ? ev.data : new Uint8Array(ev.data));
  });
  ws.addEventListener("close", (ev) => {
    if (current !== c) return;
    // A connection that never opened is a refused one: say so in the tui.
    finish(c, c.opened ? "" : `the boxes service closed the terminal (${ev.code}${ev.reason ? ": " + ev.reason : ""})`);
  });
}

function send(c, data) {
  if (c.ws.readyState === WebSocket.OPEN) c.ws.send(data);
}

function finish(c, err) {
  if (current !== c) return;
  current = null;
  if (c.ws.readyState <= WebSocket.OPEN) c.ws.close(1000);
  c.term.write("\r\n");
  c.done(err);
}
