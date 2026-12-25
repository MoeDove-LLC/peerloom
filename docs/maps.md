# Maps of the network

Peerloom draws a map of the exchange by itself, and shows maps that other programs draw. Names from the interface are in **bold**, and `>` leads from the group in the menu to the page.

## The network map

**Traffic > Network map** shows the facilities, the switches in them and the core links between the switches, with what the links carry now. There is nothing to set up beyond what the inventory already holds:

- A switch appears as soon as it is in use, in the facility of its rack.
- A line appears for each core link that is entered under **Network > Core links**. Operators also see those that are disabled.
- The values come from the counters that Peerloom reads over SNMP every five minutes. They are at most 15 minutes old; where nothing newer was read, the map says "No values" and never shows zero instead. **Traffic > Collection** says which switches do not answer.

Each half of a line belongs to the switch it begins at, and shows what that switch sends. The percentage compares the traffic with the links that are up: of two links of 100 Gbit/s one of which is down, 86 Gbit/s are 86 percent. The page **Port utilisation** counts all links of a core link and the busiest five minutes of a longer period, so its numbers differ.

The table below the map says the same in words, fullest first. A click on a line, a switch or a row opens its page. A map that is wider than the screen scrolls; **Show the whole map** fits it in, with small letters. The browser prints the page without the menu, in light colours.

### Moving switches

The map arranges itself. To change that, an operator presses **Move switches**, drags switches or whole facilities, and saves. Everybody sees the same arrangement. A switch that is added later finds a place beside the others of its facility. **Arrange automatically** gives all places back.

### Who sees it

Operators, until you change **Administration > Settings > Traffic statistics > Core links**. Whoever may see the traffic of core links may see the map, with the names of facilities, switches and core links. Visitors find it at the top of the public pages when it is open to everyone.

## Maps of other programs

If you draw maps with another program, such as PHP Weathermap, enter each under **Administration > External maps**: a name, the address of its page or picture, the height in pixels, and who may see it. It then has a page of its own, and an entry in the menu of everybody who may see it. For everybody else it looks like a map that does not exist.

Mind that Peerloom only decides who sees the page around the map. The map itself comes from the other server straight to the reader's browser. If it is not meant for everybody, that server has to check for itself who asks.

What the other server has to do:

- **Answer over https**, if Peerloom does. Browsers show nothing else inside an encrypted page.
- **Allow Peerloom to show it in a frame.** If it sends `X-Frame-Options`, remove that header for the map, and name Peerloom instead:

      Content-Security-Policy: frame-ancestors https://ixp.example.net

If the frame stays empty, press **Open in a new tab**. If the map appears there, the header is missing or too strict; the console of the browser names it.

Give the maps a host name of their own. A map under the address of Peerloom itself, for example behind the same proxy, is kept apart from Peerloom in the frame, or its scripts could do whatever the reader can. It then has no cookies and no storage in the browser, which some programs need.

The frame may load pages from the host and port of its map and from nowhere else, and the map cannot lead the page around it to another address. Links inside the map to other hosts work when they open a new window.

### Coming from the older system

The older system had the list in `config/ixp_tools.php`, under `weathermap`. The import does not read that file. Enter each map with its `name`, `url` and `height`. There, everybody could see every map; here you choose for each. If you enter them in the order of their numbers, beginning with 1, they get the same numbers again, and older links such as `/weather-map/1` lead to them.
