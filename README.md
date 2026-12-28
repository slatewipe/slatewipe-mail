# slatewipe-mail

Books invoices from a mail folder in [Slatewipe](https://slatewipe.app), an app for shared expenses. It is a small
example of what you can do with the [Slatewipe API](https://slatewipe.app/docs).

> Work in progress: so far it only lists the invoices (`--dry-run`). Booking comes next.

## Set up

1. Create a folder named “Slatewipe” in your mailbox and move invoices there, by hand or with a filter rule.
2. Create `~/.config/slatewipe-mail/config.toml`:

   ```toml
   [mail]
   server = "imap.example.com:993"
   user = "anna@example.com"
   folder = "Slatewipe"
   password_command = "pass show mail/slatewipe"
   ```

   The password never goes into this file. It is the first line that `password_command` prints, or the environment
   variable `SLATEWIPE_MAIL_PASSWORD`.
3. Run `go run . --dry-run`.

Your mail provider has to allow IMAP with a password. Gmail needs an app password; GMX and WEB.DE need IMAP turned on
in their settings. Outlook.com and Microsoft 365 do not work, because they only allow signing in through Microsoft.

## What it does with your mailbox

- It opens only this folder, read-only. Nothing is moved, deleted or marked as read.
- It looks at the last 90 days (`--days`).
- It takes PDFs up to 10 MB and JPEG, PNG or WebP images up to 5 MB, also from mails forwarded as attachments. Embedded
  images below 100 KB are ignored, they are usually logos.
- The same file counts once, even if it arrives twice.

## Development

`make check` runs the linter and all tests. They need no network and no mailbox.

## License

[MIT](LICENSE)
