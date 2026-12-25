// Fakeswitch answers SNMP like a small Arista switch, to try Peerloom without
// hardware. It is a development tool and not part of the server.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"

	"peerloom/internal/snmp/snmptest"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:1161", "address and UDP port")
	community := flag.String("community", "public", "SNMP community to accept")
	ports := flag.Int("ports", 48, "number of Ethernet ports")
	flag.Parse()
	a, err := snmptest.Start(*listen, *community, snmptest.Arista(*ports).Values())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("answering on UDP port %d\n", a.Port())
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	<-stop
	a.Close()
}
