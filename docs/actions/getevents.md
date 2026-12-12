# getevents

Lists calendar events in a mailbox.

## Commands

```bash
gomailtest ews getevents --host mail.example.com --username 'CONTOSO\user' --password "..." \
  --start 2026-01-15T00:00:00Z --end 2026-01-22T00:00:00Z --count 20
gomailtest msgraph getevents --tenantid "..." --clientid "..." --secret "..." \
  --mailbox user@example.com --count 10
gomailtest gmail getevents --credentials sa.json --mailbox user@example.com --count 10
```

## Key flags

| Flag | Env | Protocols |
|------|-----|-----------|
| `--count` | `EWSCOUNT` (10), `MSGRAPHCOUNT` (3), `GMAILCOUNT` (3) | all |
| `--start`, `--end` | `EWSSTART`, `EWSEND` | EWS only |

Times are RFC3339 (`2026-01-15T14:00:00Z`) or PowerShell sortable (`2026-01-15T14:00:00`, read as UTC).

## Protocol differences

- **EWS** lists a time window (default: the next 7 days) with recurring meetings expanded.
- **msgraph** has no time window: it returns the first `--count` events of the mailbox as Graph orders them.
- **Gmail** returns upcoming events from now, in start-time order, with recurring events expanded.

The event IDs printed by msgraph are what [respondmeeting](respondmeeting.md) takes.
- `--quiet` prints one tab-separated line per event: start, end, subject, event ID ([details](README.md#quiet-mode)).

## Log files

`_<prefix>_getevents_<date>.csv` ([prefixes and location](README.md#log-files)). EWS columns: `Action, Status, Server, Port, Username, Subject, Organizer, Start, End, Response_Time_ms, Error`. msgraph and Gmail columns: `Action, Status, Mailbox, Subject, Event_ID` (msgraph adds a summary row).

## See also

[sendinvite](sendinvite.md) · [respondmeeting](respondmeeting.md) · Protocol docs: [EWS](../protocols/ews.md#getevents--list-calendar-events), [msgraph](../protocols/msgraph.md#getevents--retrieve-calendar-events), [Gmail](../protocols/gmail.md#getevents--list-upcoming-calendar-events)
