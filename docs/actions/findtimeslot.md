# findtimeslot

Searches one other user's calendar for free meeting slots. The busy times come from the server and the free slots are computed by the tool, the same way for every protocol: within 08:00–17:00 UTC, Monday to Friday.

## Commands

```bash
gomailtest ews findtimeslot --host mail.example.com --username 'CONTOSO\user' --password "..." \
  --to colleague@example.com
gomailtest msgraph findtimeslot --tenantid "..." --clientid "..." --secret "..." \
  --mailbox user@example.com --to colleague@example.com --duration 60 --count 5
gomailtest gmail findtimeslot --credentials sa.json --mailbox user@example.com \
  --to colleague@example.com --start 2026-01-15T08:00:00Z --end 2026-01-20T17:00:00Z
```

## Key flags

| Flag | Env suffix | Protocols | Default |
|------|-----------|-----------|---------|
| `--to` (required, one address) | `TO` | all | — |
| `--duration` (minutes, 5–480) | `DURATION` | all | 30 |
| `--count` | `COUNT` | all | 3 |
| `--start`, `--end` | `START`, `END` | all | now to + 5 working days |
| `--method` (`post` or `get`) | `MSGRAPHMETHOD` | msgraph | `post` |

The working hours are fixed; there is no flag for them or for another time zone. JMAP has no free/busy API, so it has no `findtimeslot`.

## Quiet mode

`--quiet` prints one tab-separated line per free slot: start, end ([details](README.md#quiet-mode)).

## Log files

`_<prefix>_findtimeslot_<date>.csv` ([prefixes and location](README.md#log-files)). EWS columns: `Action, Status, Server, Port, Username, Recipient, Duration_Minutes, Slot_Start, Slot_End, Response_Time_ms, Error`. msgraph and Gmail columns: `Action, Status, Mailbox, Recipient, Slot_Start, Slot_End`.

## See also

[getschedule](getschedule.md) · [sendinvite](sendinvite.md) · Protocol docs: [EWS](../protocols/ews.md#findtimeslot--search-free-meeting-slots), [msgraph](../protocols/msgraph.md#findtimeslot--search-free-meeting-slots), [Gmail](../protocols/gmail.md#findtimeslot--search-free-meeting-slots)
