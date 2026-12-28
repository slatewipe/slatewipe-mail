# slatewipe-mail

Books invoices from your mailbox in [Slatewipe](https://slatewipe.app), an app for shared expenses. It is a small
example of what you can do with the [Slatewipe API](https://slatewipe.app/docs).

> Work in progress: there is no release yet.

```
2 new invoices, up to 2 scans to read

1/2  Stadtwerke Köln · "Your invoice for December"
     invoice-1224.pdf
     Reading …
     Stadtwerke Köln   84.60 EUR   2026-12-20   housing
     → Flat share: paid by Anna, split equally between Anna, Ben, Clara
     [b]ook  [e]dit  [s]kip  [q]uit: b
     Booked, invoice attached.
```

## Set up

You need Slatewipe Premium for the API and the scans.

1. In Slatewipe on the web, create an API key with the rights “Read and write” and “Scan receipts”. Also allow an AI
   provider to read your receipts, under Account, “AI for receipts”.
2. Run `go run . init`. It asks for your mailbox, the key, and which mails go to which group, and tests both accounts.
3. Run `go run . --dry-run` to list the invoices without sending anything, then `go run .` to book them.

Run `init` again to change something; Enter keeps a value.

### Settings

`init` writes `~/.config/slatewipe-mail/config.toml`. You can also edit it yourself:

```toml
[mail]
server = "imap.example.com:993"
user = "anna@example.com"
folder = "INBOX"
password_command = "pass show mail/slatewipe"

[slatewipe]
url = "https://slatewipe.app"
key_command = "pass show slatewipe/api-key"

[[rules]]
from = ["stadtwerke.example", "billing@shop.example"]
subject = ["invoice", "Rechnung"]
group = "ID of the group “Flat share”"
paid_by = "ID of the member who pays"

[[rules]]
from = ["service@paypal.example"]
subject = ["Spotify"]
body = true
group = "ID of the group “Weekend in Lisbon”"
paid_by = "ID of the member who pays"
```

The rules say which mails count and where their invoices go. The first rule that fits a mail wins.

- `from`: addresses, or domains including their subdomains.
- `subject`: the subject contains one of these texts, in upper or lower case.
- `body`: set it to `true` if the invoice is written in the mail instead of attached. If nothing is attached, the tool
  makes a PDF of the text, without links, because they may sign people in. The PDF only knows Western European letters.
- If you set `from` and `subject`, both have to fit. If you set neither, the rule takes all other mails in the folder. It must be the
  last rule, and it is not allowed for the inbox.

Password and key are never in this file. They are the first line that each command prints. On a Mac, `init` can save them
in the keychain and fills in the commands. That does not work for passwords with letters like ä or é, because macOS
prints them encoded. The environment variables `SLATEWIPE_MAIL_PASSWORD` and `SLATEWIPE_API_KEY`
go before the commands.

Your mail provider has to allow IMAP with a password. Gmail needs an app password; GMX and WEB.DE need IMAP turned on
in their settings. Outlook.com and Microsoft 365 do not work, because they only allow signing in through Microsoft.

## What it does with your mailbox

- It opens only this folder, read-only. Nothing is moved, deleted or marked as read.
- Of other mails it only sees sender, subject and the kinds of attachments, and only on your computer.
- It looks at the last 90 days (`--days`).
- It takes PDFs up to 10 MB and JPEG, PNG or WebP images up to 5 MB, also from mails forwarded as attachments. Embedded
  images below 100 KB are ignored, they are usually logos.
- The same file counts once, even if it arrives twice.

## What it does in Slatewipe

- It asks before every booking. There is no automatic mode: anyone can send you a mail, and its content can mislead
  the AI. If the AI was not sure, you have to check the fields first.
- It sends the attachments of the selected mails to Slatewipe and to the AI provider you use there. If a mail has several,
  it asks first which ones are invoices. Once booked, everyone in the group
  can open the attached invoice.
- It never books the same file twice in a group, not even after you deleted the expense. Finished invoices are listed in
  `~/.local/state/slatewipe-mail/done.json`, without names or amounts.
- If you quit and come back within 24 hours, reading the same invoice again does not cost another scan.

## Development

`make check` runs the linter and all tests. They need no network and no mailbox.

## License

[MIT](LICENSE)
