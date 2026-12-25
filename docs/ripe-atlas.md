# Paths between members, measured with RIPE Atlas

Two members are connected to the same peering LAN, and still the traffic between them may take another way, or cross the exchange in one direction only. A missing session, a filter or a wrong preference is behind that, and neither of the two sees it from their own side. Peerloom can measure it: probes of [RIPE Atlas](https://atlas.ripe.net) in the networks of the members send a traceroute to each other, and a matrix shows which paths cross the exchange, only one way or not at all.

## Setting it up

Nothing is asked at RIPE before there is a key.

1. You need an account at RIPE Atlas with credits. Whoever runs a probe earns some every day, and members of the RIPE NCC get them as well.
2. Make a key there under **My Atlas > API Keys**. It needs the permissions to schedule a new measurement and to stop a measurement, and nothing else.
3. Enter it in **Administration > Settings > RIPE Atlas**. It is stored encrypted and goes to `https://atlas.ripe.net` only. The server has to reach that address on TCP 443.
4. **Peering > RIPE Atlas > Probes > Read the probes** asks which public and connected probes stand in the networks of your members. Members are found by their AS number. From then on this happens by itself once a week. It costs no credits.

A member without a probe cannot take part. RIPE gives probes away to networks that lack one.

## A run

**Peering > RIPE Atlas > New run** asks for a VLAN, the protocol and the members, and when to begin. Offered is who uses the protocol on that VLAN and has a probe that works for it.

Between 10 members there are 90 paths, between 20 already 380: from everybody to everybody else. One measurement costs about 60 credits. The page says what a run would cost before anything is sent, and asks. A run that costs more than the limit in the settings cannot be started; 10,000 credits allow 13 members.

RIPE Atlas shows measurements and their results to everybody. That is how it works for ordinary accounts, and Peerloom marks them as public.

A run is sent in portions, 50 measurements at a time, because an account may have only a limited number at RIPE at once. A background job looks every five minutes what has become of them, and a portion takes 10 to 20 minutes. The page follows by itself. A run can be stopped at any time: what was not sent stays unsent, and what runs is stopped at RIPE too.

Nothing is paid twice. The same run cannot be started again while it is open. When the connection breaks, or the server stops in the middle, Peerloom first looks at RIPE whether it has the measurement already. That is what the mark at the end of its description is for.

For runs at regular times, use cron on the server:

    # the first of every month at 03:00, everybody on VLAN 1 with a probe for IPv4
    0 3 1 * *  root  /usr/local/sbin/peerloom-run atlas start --vlan 1 --family 4 --yes

Without `--yes` the command only says what the run would be. The number of the VLAN stands in the address of its page. `atlas runs` lists the latest runs, and `atlas probes` reads the probes at once.

## Reading the matrix

A cell shows the path from the member of the row to the member of the column, compared with the way back.

| Mark | Meaning |
|---|---|
| filled square | crosses the exchange |
| arrow to the right | crosses the exchange, but the way back does not |
| arrow to the left | does not, but the way back does |
| empty square | another way, and so does the way back, as far as that is known |
| question mark | no result |

Open a cell for the path itself. Addresses that the exchange gave out carry the name of their holder.

A path counts as crossing the exchange when one of its routers answered with an address of the exchange. Usually that is the address of the receiving member on the VLAN of the run. If the path goes over another VLAN or through a third member, the page says so. Where nobody but the probe at the end has answered, nothing can be said, and the cell has a question mark.

**Some paths look as if they went around the exchange although they do not.** A router that does not answer leaves a gap, and the gap may be just the one at the exchange. The page says how many hops gave no answer. Ask the two members before you draw conclusions.

What to do about a path in one direction only:

- Look into the peering matrix whether the two have a session or both use the route servers.
- The member whose traffic takes the other way decides about it. Its router prefers another route, or filters those that the exchange would offer.
- With route servers, look at the rules and the filtered routes of both.

## Who sees it

Operators see everything. Members see nothing until you switch on **Members see the paths from and to themselves** in the settings. Then they get a page of their own with the latest result for every member they were measured with.

Results stay until somebody deletes the run or the member. A run can be deleted once it is over.

## When something does not work

A run that gets nowhere says why on its page, with the words of RIPE under **Technical details**, and the job **Follow RIPE Atlas measurements** appears on the home page.

| The page says | What to do |
|---|---|
| does not accept the key | The key is wrong or has run out, or lacks a permission. Enter another one, and the run goes on |
| refuses new measurements | Often there are no credits left, or the limit per day is reached. Each measurement is tried three times, one round every five minutes |
| cannot be reached | Check that the server may connect to `atlas.ripe.net` on TCP 443. Nothing is lost meanwhile |
| The probe has reported nothing | The probe was not connected at that moment. Try again later |
| Given up, because it took too long | RIPE had not ended the measurement after two hours |
| did not accept this measurement | RIPE refused it three times, or it stayed unclear whether RIPE has it. Then it is not sent again |

A run in which nothing happens for a day is closed.

## What came from the older system

The older system had the beginnings of this and never offered it in its interface. The import takes over the key from `ATLAS_MEASUREMENT_KEY`, the probes, the runs and the measurements, if there are any. It reads the paths again from the answers of RIPE that were stored, because the older system could not evaluate them, and it closes runs that were still open.
