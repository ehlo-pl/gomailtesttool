# getschedule

Shows one recipient's free/busy availability over a time window (default: the next 24 hours).

## Commands

```bash
gomailtest ews getschedule --host mail.example.com --username 'CONTOSO\user' --password "..." \
  --to colleague@example.com
gomailtest msgraph getschedule --tenantid "..." --clientid "..." --secret "..." \
  --mailbox user@example.com --to colleague@example.com --viewtype free
gomailtest gmail getschedule --credentials sa.json --mailbox user@example.com \
  --to colleague@example.com --start 2026-01-15T08:00:00Z --end 2026-01-15T17:00:00Z
```

## Key flags

| Flag | Env suffix | Protocols | Meaning |
|------|-----------|-----------|---------|
| `--to` | `TO` | all | Exactly one recipient (required) |
| `--start`, `--end` | `START`, `END` | all | RFC3339 or PowerShell sortable; default now and start + 24 h |
| `--method` | `MSGRAPHMETHOD` | msgraph | `post` (`calendar/getSchedule`, default) or `get` (the recipient's `calendarView`) |
| `--viewtype` | `MSGRAPHVIEWTYPE` | msgraph | `merged` (default), `list`, `busy`, `free` |

## Protocol differences

- **EWS** and **msgraph** (`merged`) print one digit per time slot: `0` free, `1` tentative, `2` busy, `3` out of office, `4` working elsewhere.
- **Gmail** lists the busy blocks returned by the Calendar freeBusy API.
- For an EWS test of several mailboxes with a PASS/FAIL verdict, use [`ews freebusy`](../protocols/ews.md#freebusy--freebusy-availability-test).
- `--quiet` prints only the availability data, tab-separated ([details](README.md#quiet-mode)).

## Log files

`_<prefix>_getschedule_<date>.csv` ([prefixes and location](README.md#log-files)). EWS columns: `Action, Status, Server, Port, Username, Recipient, Start, End, MergedFreeBusy, First_Slot, Response_Time_ms, Error`. msgraph columns: `Action, Status, Mailbox, Recipient, Start, Availability`. Gmail columns: `Action, Status, Mailbox, Recipient, Result`.

## See also

[findtimeslot](findtimeslot.md) · Protocol docs: [EWS](../protocols/ews.md#getschedule--freebusy-availability), [msgraph](../protocols/msgraph.md#getschedule--check-recipient-availability), [Gmail](../protocols/gmail.md#getschedule--check-a-recipients-freebusy-availability)
