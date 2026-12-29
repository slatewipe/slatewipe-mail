# slatewipe-mail

Books invoices from your mailbox in [Slatewipe](https://slatewipe.app), an app for shared expenses. It is a small
example of what you can do with the [Slatewipe API](https://slatewipe.app/docs).

> An example, not a product: it comes without warranty and may change. If something does not work, please
> [open an issue](https://github.com/slatewipe/slatewipe-mail/issues), without private mails, passwords or keys.

```
2 new invoices, up to 2 scans to read

1/2  Stadtwerke Musterstadt · "Your invoice for December"
     invoice-1224.pdf
     Reading …
     Stadtwerke Musterstadt   84.60 EUR   2026-12-20   housing
     → Flat share: paid by Anna, split equally between Anna, Ben, Clara
     [b]ook  [e]dit  [s]kip  [q]uit: b
     Booked, invoice attached.
```

## Install

On macOS and Linux with [Homebrew](https://brew.sh):

```
brew install slatewipe/tap/slatewipe-mail
```

For Linux and Windows, there are also [downloads](https://github.com/slatewipe/slatewipe-mail/releases). The Windows
version passes the automatic tests, but nobody has used it with a real mailbox yet. On a Mac, use Homebrew: macOS blocks the download, because the program is not signed.

With Go: `go install github.com/slatewipe/slatewipe-mail@latest`

## Set up

You need Slatewipe Premium for the API and the scans.

1. In Slatewipe on the web, create an API key with the rights “Read and write” and “Scan receipts”. Also allow an AI
   provider to read your receipts, under Account, “AI for receipts”.
2. Run `slatewipe-mail init`. It asks for your mailbox, the key, and which mails go to which group, and tests both accounts.
3. Run `slatewipe-mail --dry-run` to list the invoices without sending anything, then `slatewipe-mail` to book them.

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
attachment = ["invoice*.pdf", "Rechnung*.pdf"]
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
  The rest of the text stays, so the group also sees details like your name or a transaction number.
- `attachment`: only files with such a name are invoices, in upper or lower case. `*` stands for any text. Without it, the
  tool asks if a mail has several files.
- If you set `from` and `subject`, both have to fit. If you set neither, the rule takes all other mails in the folder. It
  must be the last rule, and it is not allowed for the inbox.

Password and key are never in this file. They are the first line that each command prints. On a Mac, `init` can save them
in the keychain and fills in the commands. That does not work for passwords with letters like ä or é, because macOS
prints them encoded. The environment variables `SLATEWIPE_MAIL_PASSWORD` and `SLATEWIPE_API_KEY`
go before the commands.

Your mail provider has to allow IMAP with a password. So far, only Gmail is tested with a real mailbox. Gmail needs an app password; GMX and WEB.DE need IMAP turned on
in their settings. Outlook.com and Microsoft 365 do not work, because they only allow signing in through Microsoft.

## Run it as a cron job

`slatewipe-mail --auto` asks nothing. It lists new invoices that wait for you and prints nothing if there are none, so
cron only sends you a mail when there is something to do:

```
0 8 * * * /home/linuxbrew/.linuxbrew/bin/slatewipe-mail --auto
```

The job needs the password and the key without a question on the screen. A password manager that asks for a passphrase
does not work there.

### Let it book

For invoices that come regularly, a rule can allow booking without asking:

```toml
[[rules]]
from = ["billing@stadtwerke.example"]
attachment = ["Rechnung*.pdf"]
auto = true
max_amount = "120.00"
group = "ID of the group “Flat share”"
paid_by = "ID of the member who pays"
```

`--auto` then books an invoice only if all of this is true. Otherwise it waits for you.

- The domain of the sender has signed the mail (DKIM), and the signature is valid. The tool checks this itself. `from`
  needs full addresses.
- Exactly one attached file fits the rule. With `body = true`, it can also be the text of the mail. Then the rule needs a
  `subject`, as exact as possible, like “Payment to Spotify” instead of “Spotify”, and the signature has to cover the
  Message-ID of the mail: only that tells a mail from a copy of it.
- The invoice names its currency, and the amount is at most `max_amount`, in the currency of the group.
- The AI had no doubts, and the date of the invoice fits the mail.
- No other invoice of this sender was booked for this rule, or waits for you, within 25 days before or after. This catches
  most reminders and corrected invoices. `min_days` changes the number; 0 turns it off. The count starts again if you change the subject, the
  attachment or the group of the rule.

Not every sender signs its mails, or only the service that sends them does. The dry run below shows it. For such a
sender, you can set `verify_sender = false` in the rule. Then anyone who knows the address can fake a mail that gets
booked, up to your `max_amount`. All other conditions still apply. It is not possible together with `body = true`.

A signature proves who sent the mail, not that the invoice is right or meant for you. Some services, like PayPal, also
send mails with texts that strangers wrote. Only use `auto` for senders whose invoices you would book anyway, and look at
your group now and then. `slatewipe-mail --auto --dry-run` shows what would happen, without sending anything to Slatewipe.

## What it does with your mailbox

- It opens only this folder, read-only. Nothing is moved, deleted or marked as read.
- Of other mails it only sees sender, subject and the kinds of attachments, and only on your computer.
- It looks at the last 90 days (`--days`).
- It takes PDFs up to 10 MB and JPEG, PNG or WebP images up to 5 MB, also from mails forwarded as attachments. Embedded
  images below 100 KB are ignored, they are usually logos. Slatewipe keeps images only up to 3 MB: a larger one is
  read and booked, but not attached.
- The same file counts once, even if it arrives twice.

## What it does in Slatewipe

- It asks before every booking, unless you use `--auto` and a rule allows it: anyone can send you a mail, and its content
  can mislead the AI. If the AI was not sure, you have to check the fields first.
- It sends the attachments of the selected mails to Slatewipe and to the AI provider you use there. If a mail has several,
  it asks first which ones are invoices. Once booked, everyone in the group
  can open the attached invoice.
- It never books the same file twice in a group, not even after you deleted the expense. Finished invoices are listed in
  `~/.local/state/slatewipe-mail/done.json`, without names or amounts. `history.json` next to it has the days of the
  bookings.
- If you quit and come back within 24 hours, reading the same invoice again does not cost another scan.

## Development

`make check` runs the linter and all tests. They need no network and no mailbox. Every change is tested on Linux and
Windows, and once a week on macOS. Before a release, run `make check` on a Mac.

## License

[MIT](LICENSE)
