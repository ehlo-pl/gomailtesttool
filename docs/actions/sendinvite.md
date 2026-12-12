# sendinvite

Creates a meeting in the mailbox's calendar and invites attendees.

## Commands

```bash
gomailtest ews sendinvite --host mail.example.com --username 'CONTOSO\user' --password "..." \
  --to guest@example.com --start 2026-01-15T14:00:00Z --end 2026-01-15T15:00:00Z
gomailtest msgraph sendinvite --tenantid "..." --clientid "..." --secret "..." \
  --mailbox organizer@example.com --to guest@example.com \
  --start 2026-01-15T14:00:00 --end 2026-01-15T15:00:00 --timezone "Pacific Standard Time"
gomailtest gmail sendinvite --credentials sa.json --mailbox organizer@example.com \
  --to guest@example.com --start 2026-01-15T14:00:00Z --end 2026-01-15T15:00:00Z
```

## Key flags

Variables are the protocol prefix plus the flag name (`EWSTO`, `GMAILSTART`, `MSGRAPHTIMEZONE`).

| Flag | EWS | msgraph | Gmail |
|------|-----|---------|-------|
| `--subject` | ✓ | ✓ | ✓ |
| `--to` | required | required attendees | ✓ |
| `--start`, `--end` | required | default now, start + 1 h | required |
| `--body` | ✓ | — | — |
| `--cc`, `--bcc` | — | optional / informational attendees | — |
| `--timezone` | — | ✓ (default `UTC`) | — |

## Protocol differences

- **msgraph** uses the clock time of `--start` and `--end` as written, in `--timezone`; an offset in the value is not converted. `--bcc` attendees are visible to everyone. `--invite-subject` is deprecated. With no `--subject` the meeting is named `It's testing event`.
- **msgraph** exits successfully even when creating the event fails: read the console message or the log status.
- **EWS** and **Gmail** default to the subject `Automated Tool Notification`.

## Log files

`_<prefix>_sendinvite_<date>.csv` ([prefixes and location](README.md#log-files)). EWS columns: `Action, Status, Server, Port, Username, To, Subject, Start, End, Response_Time_ms, Error`. msgraph and Gmail rows have [no header](README.md#log-files): action, status, mailbox, subject, start, end, event ID.

## See also

[findtimeslot](findtimeslot.md) · [respondmeeting](respondmeeting.md) · Protocol docs: [EWS](../protocols/ews.md#sendinvite--send-a-meeting-invitation), [msgraph](../protocols/msgraph.md#sendinvite--create-calendar-invitations), [Gmail](../protocols/gmail.md#sendinvite--create-a-calendar-event-and-invite-attendees)
