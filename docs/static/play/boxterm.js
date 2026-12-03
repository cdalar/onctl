// ssh on a box, in the page: the box's terminal WebSocket (boxctl's
// /ws/terminal/{id}, the one the boxctl.io dashboard's terminal uses) in
// the page's xterm. cmd/browser_js.go mints the ticket the URL carries
// and hands the terminal over through globalThis.onctlBoxTerm.open(name,
// url, done); done(err) gives it back, when the shell exits or on Ctrl-].
//
// The protocol is boxctl's ptyrelay: the shell's output arrives as binary
// messages, what's typed goes as it is, and a resize is 0x01 followed by
// {"cols","rows"}. The server closes with 1000 when the shell exited.

const DETACH = "\x1d"; // Ctrl-], as linux.js
const RESIZE = "\x01";

let current = null; // { ws, term, done }

export function attached() {
  return current !== null;
}

export function open(term, name, url, done) {
  const ws = new WebSocket(url);
  ws.binaryType = "arraybuffer";
  const s = { ws, term, done, opened: false };
  current = s;
  term.write(`\r\nConnecting to ${name}… \x1b[2m(Ctrl-] or exit takes you back to onctl)\x1b[0m\r\n`);
  ws.onopen = () => {
    s.opened = true;
    resize(term.cols, term.rows);
  };
  ws.onmessage = (e) => {
    if (current === s) term.write(typeof e.data === "string" ? e.data : new Uint8Array(e.data));
  };
  ws.onclose = (e) => {
    if (current !== s) return;
    // 1000: the shell exited, as ssh's would.
    finish(s, e.code === 1000 ? "" : s.opened ? `the connection to ${name} closed (${e.code})` : `couldn't connect to ${name}'s terminal`);
  };
}

export function input(data) {
  const s = current;
  if (!s) return;
  const i = data.indexOf(DETACH);
  if (i >= 0) {
    if (i > 0) send(s, data.slice(0, i));
    s.ws.close(1000);
    finish(s, "");
    return;
  }
  send(s, data);
}

export function resize(cols, rows) {
  if (current) send(current, RESIZE + JSON.stringify({ cols, rows }));
}

function send(s, data) {
  if (s.ws.readyState === WebSocket.OPEN) s.ws.send(data);
}

function finish(s, err) {
  if (current !== s) return;
  current = null;
  s.term.write("\r\n");
  s.done(err);
}
