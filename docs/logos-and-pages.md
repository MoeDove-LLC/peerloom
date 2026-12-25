# Logos, own pages, and members on your website

## Logos of members

Logos are off until you switch on **Administration > Settings > Members > Members have a logo**. From then on, everybody with an account of a member can upload its logo in **My organisation > Company details**, also people who may change nothing else there. The member directory shows the logo in its list and on the page of the member. The home page reminds members that have none.

Operators can upload the logo of any member at the end of its page, also while logos are off, and so prepare them before anybody sees them.

A logo has to be a PNG file of at most 2 MB and 4000 × 4000 pixels. Peerloom scales it to a height of 80 pixels and keeps the proportions. At least 20% of the outermost line of pixels has to be fully transparent, because a logo with a filled background shows as a box on a coloured page. You can change this share or switch the rule off in the same place. It does not apply to operators.

**Members > Members > Logos** shows all logos on a light and on a dark background. That is where you see which ones will not work on your website. For a list of those with too little transparency, also among imported ones:

    sudo peerloom-run logos check

With a directory at the end, the command checks the PNG files in it instead. `--percent 50` asks for more than the settings do.

On its own pages, Peerloom puts a white logo on a dark ground in the light theme and a dark one on a light ground in the dark theme.

### The address of a logo

Each logo has a public address, such as `/logos/8/0/80bc3e….png`, which other websites can use. It has the same form as in the older system, and imported logos keep theirs. The address changes with the picture, so browsers may keep the file for good. It works whether or not logos are switched on, and ends when the logo is removed or the member deleted.

## The logo of the exchange

Upload it at the end of **Administration > Settings > Exchange**. It takes the place of the name on the sign-in page and at the head of the pages for visitors. Letters of authority have a logo of their own, in **Patch panels > Letters and mail**.

## The list of members for your website

`https://ixp.example.net/api/v4/public/content/members/0/list.json` gives your present members as JSON, without a key. `/content/members/0/list.json` gives the same. Both are open while the member directory is open to visitors, and answer 404 otherwise.

The answer is one object. Its keys are the numbers of the members, in the order of their names:

    {
      "42": {
        "type": "Full", "corpwww": "https://www.example.net", "name": "Example Net", "numberofports": 3, "joined": "2020-02-03",
        "ports": "10 Gbps + 2*100 Gbps", "logo": "https://ixp.example.net/logos/8/0/80bc3e….png",
        "autsys": 64500, "peeringpolicy": "open", "routeserver": "Yes", "ipv4": "Yes", "ipv6": "No"
      }
    }

| Field | Content |
|---|---|
| `type` | `Full`, `Associate`, `Internal` or `Pro-bono`. `Internal` is the exchange itself: leave these out if you list only members |
| `numberofports` | physical ports in any state, without those of core links |
| `ports` | the speed of each port. `2*100 Gbps` is one port of two links |
| `logo` | the address, or `false` without one. It is there also while logos are switched off in the interface |
| `autsys`, `peeringpolicy`, `routeserver`, `ipv4`, `ipv6` | not for associates |

Suspended members and those who have left or have not joined yet are missing.

## Pages of your own

**Administration > Own pages > Write a page** is for what your members or visitors should be able to read: fees, rules for connecting, who works for you. The preview beside the text shows the result while you type.

- **Languages.** Write a page in English, in Chinese or in both. Whoever uses the other language gets the one that is there.
- **Address.** The page is at `/pages/` followed by the address. Links to the former address stop working when you change it.
- **Who may read it.** At first only operators, so that you can finish it in peace. For everybody else, a page above their role looks like one that does not exist.
- **Show in the menu.** Members find the page under **The exchange**, visitors at the head of the page. The arrows in the list change the order. Without the menu, a page is still found by its address and by the search.
- **Pictures** belong to one page and can be seen by whoever may read it. Save a new page once, then add them. PNG, JPEG, GIF and WebP, at most 5 MB each.

The text is Markdown. Headings (`#`), emphasis (`**bold**`, `*italic*`), lists, links, tables, code and the pictures of the page work; **What you can write** below the text shows an example of each. Links lead to websites, to mail addresses and to pages of this site, such as `[Documents](/documents)`. HTML is shown as text, and pictures from other servers are not loaded.

Every change is in the audit log with the text before and after it.

### The support page

As long as you have not written a page with the address `support`, `/pages/support` shows the support and billing contacts from **Settings > Exchange**. Visitors and members find a link to it as soon as an email address or a phone number is entered there. To show something else, write a page with that address. It takes the place of the contacts for everybody who may read it, and the others go on seeing the contacts.

### Links from the older system

`/public-content/fees`, `/content/0/fees` and `/static/fees` lead to `/pages/fees`. The pages were files of a skin, and most of them hold code, which cannot run here. Write those again under the same address, and the links work. Pages without code come over if you copy the skin before the import, see [upgrade.md](upgrade.md#before-the-move). Only operators see them until you choose who may read them.
