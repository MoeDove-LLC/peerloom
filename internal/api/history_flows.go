package api

import "peerloom/internal/traffic"

// historyParts are the series behind a chart whose periods can be made longer.
// Pairs of members choose theirs in flowsStep.
func historyParts(t *trafficTarget) []traffic.Subject {
	if t.flows != nil {
		return t.flows.parts
	}
	return []traffic.Subject{t.subject}
}
