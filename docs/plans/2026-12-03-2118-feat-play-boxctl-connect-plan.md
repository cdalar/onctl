---
title: Connect boxctl.io from onctl.sh/play - Plan
type: feat
date: 2026-12-03
topic: play-boxctl-connect
execution: code
artifact_contract: ce-unified-plan/v1
product_contract_source: ce-brainstorm
---

# Connect boxctl.io from onctl.sh/play - Plan

## Goal Capsule

- **Objective:** A visitor to onctl.sh/play can start a real microVM and open its shell from the page without ever handling a boxctl.io token.
- **Means:** The page runs the browser login that `onctl login` already uses: the visitor approves on boxctl.io, and the token arrives in the page by itself.
- **Product authority:** The purpose is to show what onctl does on a real machine. boxctl.io is the infrastructure behind it, not what is being promoted.
- **Authority:** The Product Contract decides behaviour, the Planning Contract decides mechanism, and a unit overrides neither.
- **Stop conditions:** Stop if boxctl.io refuses the login routes from `https://onctl.sh`, or if the feature turns out to need a change on boxctl.io (R12).
- **Execution profile:** One pull request on cdalar/onctl. The implementer ships it, and it merges once checks are green.
- **Open blockers:** None.

---

## Product Contract

### Summary

The play page gets a "Connect boxctl.io" action.
The visitor approves once on boxctl.io, signing in or signing up with Google there, and the page receives the token and opens onctl on real boxes.
The visitor still needs a boxctl.io account; boxes without any account are deferred.

### Problem Frame

onctl.sh/play exists so that someone can try onctl without installing it.
The demo provider shows the terminal UI on made-up VMs, and its shell is an emulated Linux in the tab.
What onctl is for, creating a real machine and getting into it, works on the page only with the boxes provider, and that needs a boxctl.io personal token.

Getting that token today means leaving the page, signing in on boxctl.io, finding the tokens page, creating a token, copying it, coming back, opening the Tokens panel, pasting it and restarting onctl.
A first-time visitor has no reason to do all of that for a tool they have not seen work yet, so most never reach the part of the page that shows a real VM.

### Key Decisions

- **Sign in with one click; no boxes without an account.** (session-settled: user-approved — chosen over anonymous trial boxes: the service has no guest identity, no API rate limit, open outbound internet from every box, no absolute box lifetime, and a fleet cap of 30 boxes, so anonymous boxes need new server work that is sensitive to abuse.) Governs R1, R2, R3.
- **Reuse the existing browser login as it is.** The page starts a login, the visitor approves it on boxctl.io, and the page collects the token by polling. Governs R2, R3, R12.
- **The page keeps opening on demo.** A visitor without an account sees onctl working at once; real VMs are one action away. Governs R10.
- **A connected token is handled like a typed one.** Same storage rule and the same "remember" control, so there is one behaviour to explain. Governs R7.
- **The page does not revoke tokens.** A personal token cannot revoke itself on the service, so the page says where to revoke instead. Governs R9.
- **Boxes created from the page are ordinary boxes of the visitor's account.** The page does not shorten how long they live.

### Actors

- A1. Visitor: someone on onctl.sh/play, with or without a boxctl.io account.
- A2. The play page: onctl in WebAssembly and the page around it.
- A3. boxctl.io: the dashboard, where the visitor signs in and approves, and the service that issues the token and runs boxes.

### Requirements

**Connecting**

- R1. The page offers a "Connect boxctl.io" action that gives onctl a boxctl.io token without the visitor copying or pasting one.
- R2. Connecting opens boxctl.io's approval page for this login; the visitor signs in there, or signs up with Google, and approves.
- R3. After approval the page receives the token by itself and onctl starts on the boxes provider with no further input.
- R4. While it waits for the approval, the page says so and lets the visitor cancel.
- R5. When the approval is denied, the login expires, or the approval page could not be opened, the page says which happened and the visitor can connect again.
- R6. The login carries a label that lets the visitor recognise it in boxctl.io's token list as coming from onctl.sh/play.

**The token**

- R7. A token obtained by connecting is kept as a typed one is: in the open page only, and in the browser's storage only when "Remember on this device" is ticked.
- R8. Pasting a token by hand keeps working.
- R9. The page says that connecting adds a token to the visitor's boxctl.io account, that it stays valid until revoked there, and links to where it is revoked.

**Finding it**

- R10. The page still opens on the demo provider, and nothing about connecting is needed to use demo.
- R11. Choosing the boxes provider without a token leads the visitor to the connect action, not only to an error.

**Boundary**

- R12. The feature works against boxctl.io as it is today, with no change to its server or dashboard.

### Key Flows

- F1. Connect with an account
  - **Trigger:** The visitor presses "Connect boxctl.io".
  - **Actors:** A1, A2, A3
  - **Steps:** The page starts a login and opens boxctl.io's approval page. The visitor, already signed in, approves. The page collects the token and starts onctl on boxes.
  - **Outcome:** The visitor is in the terminal UI on their own boxes and can create one and open its shell.
  - **Covered by:** R1, R2, R3, R4, R6, R7

- F2. Connect without an account
  - **Trigger:** As F1, by a visitor boxctl.io has not seen.
  - **Actors:** A1, A2, A3
  - **Steps:** The approval page sends the visitor to sign in. They sign in with Google, which creates the account, and return to the approval. From there it is F1.
  - **Outcome:** As F1, with a new boxctl.io account.
  - **Covered by:** R2, R3

```mermaid
sequenceDiagram
  participant V as Visitor
  participant P as Play page
  participant B as boxctl.io
  V->>P: Connect boxctl.io
  P->>B: start a login
  B-->>P: approval link
  P->>V: opens the approval page
  V->>B: sign in, approve
  P->>B: poll for the result
  B-->>P: token, once
  P->>V: onctl on real boxes
```

### Acceptance Examples

- AE1. **Covers R3, R7.** Given "Remember on this device" is not ticked, when the visitor connects and later reloads the page, then the page has no token and offers to connect again.
- AE2. **Covers R3, R7.** Given "Remember on this device" is ticked, when the visitor connects and later reloads the page, then onctl opens on boxes without connecting again.
- AE3. **Covers R5.** Given a pending connect, when the visitor presses Deny on boxctl.io, then the page says the login was denied and the connect action is available again.
- AE4. **Covers R5.** Given a pending connect, when ten minutes pass with no approval, then the page says the login expired and the connect action is available again.
- AE5. **Covers R5.** Given the browser blocks the new window, when the visitor connects, then the page says it could not open boxctl.io and gives the approval link to open by hand.
- AE6. **Covers R4.** Given a pending connect, when the visitor cancels, then the page stops waiting and nothing is stored, even if the login is approved afterwards.
- AE7. **Covers R11.** Given no token, when the visitor picks the boxes provider, then they are shown the connect action.
- AE8. **Covers R10.** Given a first visit, when the page loads, then onctl opens on demo and no boxctl.io request is made.

### Success Criteria

- A visitor with a boxctl.io session goes from the page to a shell on a real box with one click on the page and one on boxctl.io, and no typing of credentials.
- Nothing the page sends leaves the visitor's browser for anywhere but boxctl.io, as the Tokens panel already promises.

### Scope Boundaries

Deferred for later:

- Boxes with no account at all: a short-lived, tightly limited trial box. It needs a guest identity, request limits, no outbound internet, an absolute lifetime and reserved capacity on the service.
- Revoking the token from the page, and tokens that expire on their own. Both need the service to allow them.
- Rewording boxctl.io's approval page, which speaks of `boxctl login` and "the terminal", for a login that came from a web page.
- Shorter lifetimes or automatic cleanup for boxes created from the page.

Not part of this work:

- Promoting boxctl.io sign-ups. A new account is a side effect of connecting, not the goal.
- Anything for the Hetzner provider.

### Dependencies / Assumptions

- boxctl.io keeps answering browser requests from `https://onctl.sh` on its login routes, as it does today.
- boxctl.io sign-in stays open to any Google account. No invite or waitlist gate was found in the dashboard's sign-in; whether box creation can be waitlisted separately was not checked.
- The service caps pending logins at 10 per caller address. How it derives that address behind its proxy was not checked, so many visitors behind one address could hit the cap.
- A visitor's boxes count against their account's limit of 2 active boxes, and an idle box is paused after an hour.

### Sources / Research

- `docs/static/play/index.html`, `docs/static/play/play.js`: the Tokens panel, the "remember" rule, and how the token reaches onctl.
- `cmd/browser_js.go`: the providers the page offers and the message shown when boxes has no token.
- `pkg/boxesapi/login.go`: `StartLogin` and `PollLogin`, the client side of the browser login.
- boxctl-io/boxctl `server/cmd/server/login.go` and `server/internal/auth/login.go`: the login routes need no token, a login can be polled without a callback, it waits 10 minutes, and the token is returned once.
- boxctl-io/boxctl `server/cmd/server/cors.go`: `https://onctl.sh` is allowed on `/api/*`. A preflight to the login route from that origin answered 204 on 2026-12-03.
- boxctl-io/boxctl `server/cmd/server/main.go`: token routes are dashboard-only, so a personal token cannot revoke itself; `server/internal/auth/tokens.go` has no expiry.
- boxctl-io/boxctl `dashboard/app/cli/login/page.tsx` and `dashboard/auth.ts`: a signed-out visitor is sent to sign in and back, and any Google account is accepted.

---

## Planning Contract

Product Contract preservation: Product Contract unchanged. The four questions deferred to planning are answered by KTD1 to KTD4 and KTD6.

### Key Technical Decisions

- KTD1. **The login runs in the page's script, not in onctl's WebAssembly.** It is two `fetch` calls and a timer, and its result is a value for the `ONCTL_BOXES_TOKEN` field the page already owns. Running it in Go would add a JS bridge for promises and cancellation, and the token would still have to come back to the page to be stored. It instantiates the settled login choice (R2, R3, R12).
- KTD2. **The login logic is its own module, `docs/static/play/connect.js`, with `fetch`, the timer and the clock passed in.** That makes it testable with Node's built-in test runner, with no browser and no new dependency. `play.js` keeps only the DOM wiring.
- KTD3. **boxctl.io opens in a new tab, reserved inside the click.** The tab is opened empty while the click is still being handled, and pointed at the approval page once the login has started. A tab opened after the request returns is what popup blockers stop. When the tab cannot be opened, the page shows the approval link (AE5). The link is shown during every wait, so a visitor who closed the tab can reopen it.
- KTD4. **The label is `onctl.sh/play`.** It has no `cli: ` prefix, so boxctl.io's approval page shows it as it is, and the token list shows where the token came from (R6).
- KTD5. **The page polls at the interval the service gives, one request at a time.** The service forgets a login on the first `approved` answer and answers `expired` after that, so a second request in flight could lose the token.
- KTD6. **The stale-token-on-Restart bug stays out.** Connecting always sets a token and then restarts, so it never clears one. See Scope Boundaries.
- KTD7. **A successful connect goes through the page's existing paths.** It puts the token in the `ONCTL_BOXES_TOKEN` field, selects the boxes provider, calls the existing `persist()` and restarts onctl as the Restart button does. R7 then holds by construction, with no second storage rule.
- KTD9. **The strip shows the login's code.** boxctl.io's approval page tells the visitor to approve only when the requester shows the same code, and the start route needs no credentials, so anyone can start a login with this label. The code is what ties an approval to this page.
- KTD8. **The service address is a constant in `connect.js`.** `https://vms-backend.boxctl.io` is already named in the page's own text, and the page has no way to choose another service.

### High-Level Technical Design

The connect action is one state machine in the page. `connect.js` owns the transitions that involve the network; `play.js` renders each state in a strip under the header.

```mermaid
stateDiagram-v2
  [*] --> idle
  idle --> starting: Connect pressed, tab reserved
  starting --> waiting: login started, tab sent to boxctl.io or link shown when the tab was blocked
  starting --> failed: start refused or unreachable
  waiting --> connected: poll says approved, token present
  waiting --> failed: denied, expired, or approved without a token
  waiting --> idle: Cancel
  failed --> starting: Connect pressed again
  connected --> [*]: token in the field, onctl restarts on boxes
```

A poll that fails on the network is not a transition: the page keeps waiting and tries again at the next interval, until the login's own lifetime has passed.

### Assumptions

- The approval page works in a normal tab that was opened by script and then navigated. Nothing in the dashboard code depends on how the tab was opened.
- Opening the Tokens panel is not needed to connect. The connect button and its strip live outside that panel.

### Scope Boundaries (planning)

Considered and not built:

- Polling at once when the tab becomes visible again. Browsers only slow a hidden tab's timers to one a minute after it has been hidden for five minutes, so the ordinary approval is not delayed. It would be built if visitors are seen waiting after they return.

- Fixing "clear the token, press Restart, the old token is still used". The connect flow cannot reach it (KTD6). It would be built if this work added a way to disconnect.
- Fetching the token after Cancel so that it does not stay unused in the visitor's account. The service only issues it on approval, and a cancelled login that is approved later leaves a token nobody holds. R9's text tells the visitor where tokens are revoked.
- A browser test in CI. The repository has no browser test setup, and the login logic is covered by the Node tests in U1. A browser run is part of local verification instead.

### Risks

- A visitor behind a shared address may hit the service's cap of 10 pending logins and get a 429. The page reports it as "boxctl.io is busy, try again in a few minutes" (U1).
- The approval page says `boxctl login` and "the terminal", and asks the visitor to match a code. The strip supplies the code (KTD9); rewording the page is deferred in the Product Contract.
- Removing the token step may bring more boxes than the fleet of 30 holds. A paused box keeps its slot until it is deleted, by default a day after it was paused. Each account is limited to 2 active boxes, and nothing on the page can limit it further (R12). See Deferred / Open Questions.
- If the browser discards the play tab while the visitor signs in, the approval still issues a token that nobody collects, as with Cancel. R9's text says where it is revoked.

---

## Implementation Units

### U1. Login client module

**Goal:** A module that starts a boxctl.io browser login and waits for its result, with cancel.

**Requirements:** R3, R4, R5, R6, R12; AE3, AE4, AE6.

**Dependencies:** None.

**Files:**
- `docs/static/play/connect.js` (new)
- `web/play/connect.test.mjs` (new; outside `docs/static` so it is not published)
- `.github/workflows/docu-test-deploy.yml` (run the Node tests with the docs check, and count `web/play` as a docs change)

**Approach:**
- One exported function starts a login with the label of KTD4 and returns the approval link, the code, the poll key, the interval and the lifetime.
- One exported function waits on a started login and resolves to one of `approved` with the token, `denied`, `expired` or `cancelled`. It takes an abort signal for Cancel and polls as KTD5 says.
- `fetch`, the timer and the clock are parameters with browser defaults (KTD2).
- A start that is refused rejects with a message that names the cause: 429 as busy, anything else with its status, a network failure as unreachable.
- `approved` without a token is reported as a failure, because the service hands the token out once.
- The poll request carries no credentials and no custom headers.

**Patterns to follow:** `pkg/boxesapi/login.go` for the request and reply shapes; `docs/static/play/boxterm.js` for module style.

**Test scenarios:** the seam is the injected `fetch`, so these catch protocol and state mistakes and miss real CORS behaviour, which the browser run in the Verification Contract covers.
- Start posts JSON with label `onctl.sh/play` to `/api/cli-login` and returns the reply's link, code, key, interval and lifetime.
- Start on a 429 rejects with the busy message; on a 500 rejects with the status; on a thrown `fetch` rejects as unreachable.
- Start with a reply that has no id or no link rejects.
- Wait returns `approved` and the token after two `pending` polls, and makes no request after that.
- Covers AE3. Wait returns `denied` when a poll says denied.
- Covers AE4. Wait returns `expired` when a poll says expired, and also when the lifetime passes on the injected clock while every poll says pending.
- Covers AE6. Wait returns `cancelled` when the signal aborts, makes no further request, and never yields a token even if the next poll would have said approved.
- A poll that throws once is retried at the next interval and the wait still ends `approved`.
- `approved` with an empty token is reported as a failure.
- A second poll is not sent before the first has answered.

**Verification:** The Node tests pass locally and in the "Test deployment" check.

### U2. Connect action on the page

**Goal:** The visitor can press "Connect boxctl.io", follow the wait, and land in onctl on boxes.

**Requirements:** R1, R2, R3, R4, R5, R7, R8, R9, R10, R11; F1, F2; AE1, AE2, AE5, AE7, AE8.

**Dependencies:** U1.

**Files:**
- `docs/static/play/index.html`
- `docs/static/play/play.js`
- `docs/static/play/play.css`
- `cmd/browser_js.go` (the message shown when boxes has no token)

**Approach:**
1. Add a "Connect boxctl.io" button to the header and a strip under it for the connect state, hidden when idle.
2. On press, reserve the tab inside the click, start the login, then send the tab to the approval link (KTD3). If the tab could not be reserved, the strip says so and stays in the waiting state with the link; the visitor connects again through Cancel.
3. While waiting, the strip says the page is waiting for approval on boxctl.io, shows the code (KTD9), the link and a Cancel button, and the button in the header is disabled. onctl keeps running underneath.
4. On `approved`, apply the token as KTD7 says and close the strip. If a shell holds the terminal, the restart waits for it, so the strip stays and says to press Ctrl-] to leave the shell; it closes when onctl has restarted. On `denied`, `expired` or a failed start, the strip says which, and the header button works again. On `cancelled`, the strip closes.
5. The strip carries R9's text while idle-prompting and waiting: connecting adds a token to the visitor's boxctl.io account, valid until revoked at `boxctl.io/dashboard/tokens`.
6. When the provider select changes to boxes and the token field is empty, open the strip with a prompt to connect (AE7). Do the same when the page starts on boxes without a token. The prompt never replaces a waiting or failed strip.
10. The header button is shown while the boxes token field is empty and hidden otherwise. The strip is a status region for assistive technology, and its text says that "Remember on this device" in Tokens keeps the visitor connected.
7. Change the Go message for boxes without a token to point at the Connect button, so a `:provider boxes` switch inside the terminal leads there too. Hetzner's message keeps its wording.
8. Update the footer and the Tokens panel text so they mention connecting as the way to get a boxctl.io token; the token field stays (R8).
9. No request to boxctl.io is made before the button is pressed (AE8).

**Patterns to follow:** the `#tokens` panel in `index.html` and `play.css` for the strip; the Restart handler in `play.js` for restarting onctl.

**Test scenarios:** these run in a real browser against the local build, served as `https://onctl.sh/play/` by request interception, with the two login routes answered by the test.
- Covers F1 / AE1. Press Connect, the test answers pending then approved: the strip shows waiting, then onctl restarts and the header shows boxes; after a reload with "Remember" off the token field is empty and the Connect button is offered.
- Covers AE2. The same with "Remember" ticked: after a reload the token field is filled and onctl opens on boxes.
- Covers AE3. The test answers denied: the strip says the login was denied and Connect is enabled.
- Covers AE5. With `window.open` returning null: the strip says boxctl.io could not be opened and shows the approval link.
- The waiting strip shows the code from the start reply.
- Approve while a demo shell is open: the strip says to press Ctrl-], and after Ctrl-] the header shows boxes.
- Change the provider during a pending connect: the waiting strip, its link and Cancel remain.
- Covers AE6. Press Cancel while pending: the strip closes, polling stops, and the token field stays empty when the test later answers approved.
- Covers AE7. Select boxes with no token: the strip opens with the connect prompt.
- Covers AE8. Load the page and wait: no request to `vms-backend.boxctl.io` is seen.
- Pasting a token into the field and pressing Restart still opens boxes (R8).

**Verification:** The scenarios pass in the local browser run, the WebAssembly build succeeds, and the existing `cmd` tests pass.

---

## Verification Contract

- `node --test web/play/` passes.
- `web/wasm/build.sh` builds the page's WebAssembly; `go build ./...` and `go test ./cmd/...` pass; `golangci-lint` reports nothing new.
- The local browser run of U2's scenarios passes against the built page.
- One live check from the browser run, with the real service: starting a login from origin `https://onctl.sh` returns an approval link on `boxctl.io`, and one poll of it returns `pending`. This proves the routes answer the page's origin. The pending login is left to expire.
- The approval click itself needs a signed-in boxctl.io session. It is done by hand after deploy, and the report says whether it was done.
- No box is created by these checks. If one is, it is deleted before the work is reported done.

## Definition of Done

- R1 to R12 hold, and each acceptance example is covered by a passing check or named as checked by hand.
- U1 and U2 meet their Verification lines.
- The pull request's checks are green.
- No experiment code, debug output or unused markup is left in the diff.
- After the deploy, the page at onctl.sh/play shows the Connect button and still opens on demo.

## Deferred / Open Questions

These are review items left for the author. They do not block implementation.

### From 2026-12-03 review

- **One-click real boxes can fill the 30-box fleet** — Risks (P2, adversarial, confidence 75)

  A few dozen visitors who each create a box and leave can hold the fleet at capacity for about a day, so later visitors and existing boxctl.io users are waitlisted. The page cannot limit this without a server change. The decision is whether to accept the risk as recorded, or to shorten box lifetimes or raise capacity on boxctl.io before promoting the page. Production's capacity and delete-after values were not checked.
