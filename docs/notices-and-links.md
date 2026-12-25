# Notices and links of the exchange

**Administration > Notices and links** holds the short texts that your exchange shows on pages, and its links in the menu. Everything is empty at first, and an empty text shows nothing.

## Notices

| Place | Where it stands | Who sees it |
|---|---|---|
| **Home page of members** | at the top of their first page, above the list of what to do | everybody with an account of a member. The home page of operators is another one |
| **Sign-in page** | above the form. A long text scrolls, so that the form stays in sight | everybody, also without an account |
| **Route server rules** | above the filter rules of a member. Say there how long a change takes until it is live | members, if they have that page, and operators |
| **MAC addresses** | on the page of a port, above its VLANs | members who may change MAC addresses. **Port rules** says who that is |
| **Footer** | one line below every page and on the sign-in page | everybody, also without an account |

Open a place to write its text, in English, in Chinese or in both. Whoever uses the other language gets the one that is there. The preview below the field shows the result while you type.

The texts are Markdown: `**bold**`, `*italic*`, lists, headings, tables and links. A link leads to a website, to a mail address or to a page here, such as `[Documents](/documents)`. HTML is shown as text, and pictures do not work here.

Without **Show this text**, a text is kept and nobody sees it. That is for one that you prepare, or that you need again at the next maintenance. The list marks a text that no member can see because they do not have its page.

For something that concerns one member, share a note with it instead. For longer texts, give your members a document and link to it in the notice.

## Links in the menu

**Add link** takes a name in one or both languages, an address, and who sees the link: everyone, members, their managers, or only operators. Links stand in the menu in a group of their own, **Links**, below everything else, and the search finds them too. Visitors see the links for everyone at the head of the page. Websites open in a new tab. The arrows in the list change the order.

An address can be a website, `mailto:` with a mail address, or a page here that begins with `/`. If `https://` is missing, it is added.

## Coming from the older system

There, these texts were files of a skin, and every page could be replaced. Copy the directory `resources/skins` as well before the import, see [upgrade.md](upgrade.md#before-the-move).

| File of the skin | Here |
|---|---|
| `dashboard/dashboard-info` | **Home page of members** |
| `rs-filter/introduction` | **Route server rules** |
| `layer2-address/customer-edit-msg` | **MAC addresses** |
| `layouts/footer-content` | **Footer** |
| `layouts/header-documentation`, `layouts/staff-links` | **Links in the menu** |
| `layouts/footer-custom` | nothing. Scripts of others, for example to count visitors, would run with the rights of whoever is signed in, and browsers refuse them here |

The import takes over texts without program code and leaves them switched off, because they were made for other pages. Look at them and switch on what is still right. Links come over for operators only: choose who sees them. The report names the files that hold code or could not be read. Write those texts again.

What `IXP_FE_RS_FILTERS_TIME_TO_LIVE` in the older `.env` told members about when their rules take effect stands above the rules right after the import. Only if the skin had an introduction as well, both wait together until you switch them on.

Every change is in the audit log with the text before and after it.
