# Code Review Results - gomailtesttool

**Scope:** Newest fragment in `apps/HybridTest`: the meetings suite (phase 3), commit `2817fb6` (2026-12-14, "hybridtest: meetings suite") plus the calendar wiring in that commit. The EWS and Graph meeting calls it depends on (`d0b0229`) are included where they decide the suite's result. This is not a full-repo review.
**Method:** Traced one meeting from create, through the attendee calendar view and accept, to the organizer's attendee list and cleanup. Compared that path with the pass criteria in `apps/HybridTest/README.md`. Ran the meetings unit tests, the EWS end-to-end baseline, and the EWS/Graph calendar API tests.

The suite shape is sound: both hybrid directions, same-side baselines, a unique subject, separate slots, and cleanup that still runs after Ctrl+C. The findings below are places where a live hybrid run would record the wrong cause, or would leave mail that contradicts the result.

## 1. Correctness findings

### 1.1 Major: Deleting the attendee's copy sends the organizer a decline

- **Location:** `apps/HybridTest/internal/suite/meetings.go:114-129` (attendee delete, then organizer delete); `apps/HybridTest/internal/backend/backend.go:275-277` and `387-389` (`DeleteSeed`); `internal/protocols/ews/calendar.go:133-152` (`SendMeetingCancellations="SendToAllAndSaveCopy"` on every delete); `internal/protocols/msgraph/calendarapi.go:265-277` (`DeleteEvent`).
- **Issue:** Cleanup always removes the attendee's calendar item first, then the organizer's. Both calls go through `DeleteSeed`. EWS `DeleteItem` always sets `SendMeetingCancellations` to `SendToAllAndSaveCopy`. For the organizer that sends the cancellation the README describes. For the attendee it sends a **decline** to the organizer. Graph `DELETE /events/{id}` does the same when the mailbox is an attendee. The comment in `runMeeting` says only the organizer delete notifies anyone. That is true for a plain appointment (free/busy seeds have no attendees) and false for a meeting.
- **Impact:** Every meeting that was found on the attendee's calendar, including a passing one, leaves a decline in the organizer mailbox, followed by the cancellation. After a FAIL of "acceptance did not reach", the decline arrives as part of cleanup, so a message trace shows the attendee declining. The README tells the hybrid team that the invitation, the acceptance, and the cancellation are what remain (`apps/HybridTest/README.md:125-130`). The decline is a message the test itself created, and it points at the wrong fault (the attendee refused) for the fault the suite is meant to catch (the response never came back).
- **Recommendation:** Delete the attendee's copy without notifying. On EWS that is `SendMeetingCancellations="SendToNone"` (a separate method, or a flag on `DeleteSeed`; free/busy seeds can keep the current call). On Graph, cancel from the organizer first and skip the attendee delete when that cancellation is what clears the copy; if the attendee item must still be removed, do it only after the result is recorded and document the decline until Graph can suppress it. Extend the EWS fake and `fakeCal.DeleteSeed` so a test fails if the attendee delete would notify.

### 1.2 Medium: A meeting a couple of hours off is reported as missing

- **Location:** `apps/HybridTest/internal/suite/meetings.go:134` (search window) and `161-163` (exact `time.Equal`); README symptom table `apps/HybridTest/README.md:53-55`.
- **Issue:** The attendee calendar is searched from one hour before the slot start until one hour after the slot end. With the default 30 minute duration that window is `[start-1h, start+1h30m)`. The pass/warn check then requires the start and end to be the same instant. A shift that still overlaps the window becomes WARN ("time zone conversion?"), which is what the README promises. A shift of two hours or more does not overlap the window, so `FindItems` returns nothing and the test FAILs with "the invitation did not appear" and the hint about calendar processing and the Inbox. `TestMeetingsProblems` only shifts by one hour (`suite_test.go` time shift on `op1>op2`), which still overlaps, so the suite stays green for the case the README calls a WARN. `fakeExchange.calendarView` also ignores the requested `CalendarView` range, so the EWS end-to-end test cannot catch a window that does not contain the item.
- **Impact:** On a mailbox whose calendar shows the meeting in local time, or after a one-sided timezone conversion of two hours (Central European Summer Time, or a second conversion on top of CET), the report says automatic calendar processing is off or the invite was rewritten. The hybrid team then looks at `Get-CalendarProcessing` and TNEF. Exit code 2. The same meeting inside the one-hour pad would have been exit code 1 with the time in the message.
- **Recommendation:** Search a wide window (the UTC day, or ±12h) by subject. If the subject is there at another time, WARN and put both instants in the evidence. FAIL "did not appear" only when the subject is absent from that wider window. Add a unit case whose shift is two hours and expect WARN, and make the EWS fake apply the `CalendarView` start and end.

### 1.3 Medium: The first SMTP attendee hides an accepted X.500 entry

- **Location:** `apps/HybridTest/internal/suite/meetings.go:229-241` (`pickAttendee`); response mapping `apps/HybridTest/internal/backend/backend.go:295-308` and `341-353`.
- **Issue:** `pickAttendee` returns the first entry whose address matches the invited SMTP address. The X.500 fallback runs only when the list has a single entry and that address does not match. An on-premises organizer often keeps the SMTP address that was invited and a directory-resolved EX/X.500 address. If the SMTP row stays `NoResponseReceived` (`none`) and the resolved row is `Accept`, the loop returns the SMTP row and the poll waits until timeout.
- **Impact:** `meetings.<on-prem>-invites-<cloud>` (and the on-premises baseline) FAILs with "the acceptance did not reach" while the organizer's calendar item already shows Accept on the resolved attendee. That is the opposite of the fallback the comment describes.
- **Recommendation:** If the SMTP entry is present and already `accepted`, use it. If it is still `none` and exactly one other entry is `accepted`, use that entry and store both addresses in the evidence. Keep failing when nobody is `accepted`. Add a fake attendee list of two (SMTP `none`, X.500 `accepted`) and expect PASS.

## 2. Smaller findings

### 2.1 Minor: Ctrl+C is stored as "did not arrive within 15m"

- **Location:** `apps/HybridTest/internal/suite/meetings.go:147-153`, `190-196`, and `211-226` (`poll`); report write `apps/HybridTest/internal/cli/cli.go:246-260`.
- **Issue:** `poll` returns false when the context is cancelled. The caller then sets FAIL and the text says the invitation or the acceptance did not arrive within `meetings.timeout`, including the calendar-processing hint. `run` writes `results.json`, `junit.xml`, and `report.html` before it notices `ctx.Err()` and exits 2 with "interrupted".
- **Impact:** A pipeline that reads the JUnit file after an operator stops a long wait records a calendar failure. The console line at the end says the run was interrupted. Mail flow already judges a cancelled probe as "not delivered"; the meetings text is more specific, so it names the wrong Exchange feature.
- **Recommendation:** If `ctx.Err()` is set, set the result message to the context error (or skip writing a FAIL for tests that had not finished) and keep the process exit as interrupted.

### 2.2 Minor: Slots are one hour apart regardless of `meetings.duration`

- **Location:** `apps/HybridTest/internal/suite/meetings.go:62-67` and `78`; limits in `apps/HybridTest/internal/config/config.go:447-468`.
- **Issue:** Each selected test starts one hour after the previous one. `meetings.duration` may be any value of at least 5 minutes. The default 30 minutes fits. A duration of one hour or more makes the parallel meetings overlap on the shared organizer (`op1` organizes both the cloud test and the on-premises baseline at the same time). There is also no check that `meetings.timeout` is at least `meetings.poll`. `poll` always sleeps a full poll interval after a failed check, so the wait can run about one poll past the configured timeout.
- **Impact:** Overlapping meetings still match on subject, so they can pass, but they share a calendar with another live meeting request and make a failure harder to read. A short timeout does not stop the wait at the configured instant.
- **Recommendation:** Step slots by `max(duration, 1h)`, or reject `duration` greater than the step. Reject `timeout` shorter than `poll`, and sleep only until the deadline.

### 2.3 Withdrawn: fractional calendar timestamps do parse

- **Location:** `internal/protocols/ews/utils.go:13-28` (`parseFlexibleTime`).
- **Recheck:** On the Go 1.25 toolchain, `time.Parse` accepts a fractional second even when the layout omits it. `2026-12-15T10:00:00.000Z` and `2026-12-15T10:00:00.0000000Z` match `time.RFC3339`. `2026-12-15T10:00:00.0000000` matches `2006-01-02T15:04:05`. `parseFlexibleTime` therefore accepts the forms this section originally rejected. An item whose start or end matches neither layout is still skipped inside a successful `FindCalendarItems`, but that is not the fractional-second case. Removed from the backlog.

### 2.4 Minor: `validate` does not show the meetings settings

- **Location:** `apps/HybridTest/internal/cli/cli.go:178-182`. The code-layout line in `apps/HybridTest/README.md` (the `internal/config` row) also stops at free/busy.
- **Issue:** `validate` prints mail-flow timeout, warn-after, and poll. It does not print `meetings.offset`, `duration`, `timeout`, or `poll`. Those four values decide the slot, the overlap in 2.2, and both waits.
- **Recommendation:** Print the meetings block next to the mail-flow line, and mention meetings in the config row of the code layout.

## 3. Prioritized backlog

Score = (Impact + Risk) × (6 − Effort), each 1–5.

| # | Item | Impact | Risk | Effort | Score |
|---|------|--------|------|--------|-------|
| 1 | Silent delete of the attendee's copy; organizer delete sends the only cancellation (1.1) | 4 | 5 | 2 | 36 |
| 2 | Wider subject search; WARN on a shifted time; FAIL only when the subject is absent (1.2) | 4 | 3 | 2 | 28 |
| 3 | Honor an accepted X.500 row when the SMTP row is still unanswered (1.3) | 3 | 3 | 2 | 24 |
| 4 | Do not record Ctrl+C as a 15 minute timeout (2.1) | 2 | 3 | 1 | 25 |
| 5 | Keep `meetings.duration` inside the slot step; require timeout ≥ poll (2.2) | 2 | 2 | 1 | 20 |
| 6 | Print meetings settings from `validate` (2.4) | 1 | 2 | 1 | 15 |

Item 4 scores with item 2 on the formula and is smaller to land. Item 1 is the one to fix before the first run against the real hybrid: the migration note still says that run has not happened, and the decline is invisible to the current fakes. Section 2.3 was withdrawn after a recheck: fractional timestamps do parse.

## 4. Validation

- `go test ./apps/HybridTest/... ./internal/protocols/ews/ ./internal/protocols/msgraph/ -count=1 -timeout 180s -run "Meeting|Calendar|FindEvent|Attendee|BackendEndToEnd|LoadPlan|ViewEvents"`: all matched packages passed (`backend`, `config`, `suite`, `ews`, `msgraph`). `cli` and `report` had no tests selected by that filter.
- The passing tests do not cover attendee-delete notifications, a two-hour time shift, a two-address attendee list, or a cancelled context. `TestBackendEndToEndEWS` covers the on-premises baseline only (`meetings.op1-invites-op2`), against a fake that creates the attendee copy in the same `CreateItem` and deletes without checking `SendMeetingCancellations`.
- No source code was changed.

## 5. Summary

The meetings suite does the flow the design describes: the organizer invites, the attendee must see the meeting and accept, and the organizer must record that acceptance, with baselines beside the hybrid directions. Before relying on it against the real hybrid, stop the attendee cleanup from sending a decline, and treat a meeting that is present at the wrong time as a time WARN rather than a missing invitation. The X.500 fallback should still count an acceptance when Exchange stored it on the resolved address next to the original SMTP row. Interrupted waits and slot spacing are smaller follow-ups. The fractional-timestamp finding was withdrawn: those values parse. No source code was changed as part of this review.
