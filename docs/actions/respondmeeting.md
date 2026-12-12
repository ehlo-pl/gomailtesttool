# respondmeeting

Accepts, declines or tentatively accepts a meeting request. Offered by EWS and msgraph.

## Commands

```bash
gomailtest ews respondmeeting --host mail.example.com --username 'CONTOSO\user' --password "..." \
  --item-id "AAMk..." --response accept
gomailtest msgraph respondmeeting --tenantid "..." --clientid "..." --secret "..." \
  --mailbox user@example.com --event-id "AAMk..." --response decline --comment "Out of office"
```

## Key flags

| Flag | EWS env | msgraph env | Meaning |
|------|---------|-------------|---------|
| `--item-id` | `EWSITEMID` | — | EWS ItemId (required on EWS) |
| `--event-id` | — | `MSGRAPHEVENTID` | Graph event ID (required on msgraph) |
| `--response` | `EWSRESPONSE` | `MSGRAPHRESPONSE` | `accept`, `decline` or `tentative` (required) |
| `--comment` | `EWSCOMMENT` | `MSGRAPHCOMMENT` | Text to include |
| `--send-response` | `EWSSENDRESPONSE` | `MSGRAPHSENDRESPONSE` | Default `true`; `--send-response=false` does not notify the organizer |
| `--change-key` | `EWSCHANGEKEY` | — | Optional concurrency check |

msgraph needs the `Calendars.ReadWrite` permission. The msgraph ID is printed by [getevents](getevents.md).

## Log files

`_<prefix>_respondmeeting_<date>.csv` ([prefixes and location](README.md#log-files)). EWS columns: `Action, Status, Server, Port, Username, ItemID, Response, SendResponse, Response_Time_ms, Error`. msgraph rows have [no header](README.md#log-files): action, status, mailbox, event ID, response.

## See also

[getevents](getevents.md) · Protocol docs: [EWS](../protocols/ews.md#respondmeeting--respond-to-meeting-requests), [msgraph](../protocols/msgraph.md#respondmeeting--respond-to-meeting-requests)
