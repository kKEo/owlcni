package ctl

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kKEo/owlcni/internal/api"
	"github.com/kKEo/owlcni/pkg/observe"
)

// table returns a writer that aligns tab-separated columns. Call Flush.
func table(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
}

func yesNo(b bool, yes, no string) string {
	if b {
		return yes
	}
	return no
}

func compact(v any) string {
	if v == nil {
		return "nothing"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// renderSteps prints the steps of one call, one line each.
func renderSteps(w io.Writer, steps []observe.Event) {
	tw := table(w)
	for i, e := range steps {
		result := e.Result
		if e.Error != "" {
			result += ": " + e.Error
		}
		fmt.Fprintf(tw, "  %2d.\t%s\t%s\t%.2f ms\t%s\n", i+1, e.Step, e.Object, e.DurationMS, result)
	}
	_ = tw.Flush()
}

// hop says how a packet gets to the other node: "via" it as the next router
// (static routes), or wrapped in UDP "to" it (VXLAN).
func hop(r api.Routes) string {
	if r.Module == "vxlan" {
		return "tunnel to"
	}
	return "via"
}

// renderRoutes prints a node's routes to the other nodes, with a mark for
// each that is wanted but missing from the kernel, or the other way round.
func renderRoutes(tw io.Writer, prefix string, r api.Routes) (problems int) {
	installed := map[string]string{}
	for _, i := range r.Installed {
		installed[i.PodCIDR] = i.Via
	}
	wanted := map[string]bool{}
	for _, want := range r.Wanted {
		wanted[want.PodCIDR] = true
		state := "installed"
		switch via, ok := installed[want.PodCIDR]; {
		case !ok:
			state = "MISSING from the kernel"
			problems++
		case via != want.Via:
			state = "WRONG: the kernel has " + hop(r) + " " + via
			problems++
		}
		fmt.Fprintf(tw, "%s%s\t%s %s\t%s\t%s\n", prefix, want.PodCIDR, hop(r), want.Via, want.Node, state)
	}
	for _, i := range r.Installed {
		if !wanted[i.PodCIDR] {
			fmt.Fprintf(tw, "%s%s\t%s %s\t\tSTALE: no node has this pod range\n", prefix, i.PodCIDR, hop(r), i.Via)
			problems++
		}
	}
	return problems
}

func moduleNote(r api.Routes) string {
	switch r.Module {
	case "vxlan":
		return " (vxlan: packets are wrapped in UDP and sent to the other node)"
	case "static":
		return " (static: the other node is the next hop)"
	}
	return ""
}

// RenderExplain prints a pod's network story.
func RenderExplain(w io.Writer, r api.PodReport, jaegerURL string) {
	fmt.Fprintf(w, "Pod %s on node %s\n", r.Pod, r.Node)

	fmt.Fprintln(w, "\nAddress")
	if r.Lease != nil {
		addr := r.Lease.IP.String()
		if r.Attachment != nil {
			addr = r.Attachment.Address
		}
		fmt.Fprintf(w, "  %s, leased from the node's range %s since %s\n", addr, r.PodCIDR, r.Lease.Time.UTC().Format(time.RFC3339))
		fmt.Fprintf(w, "  container %s, interface %s\n", r.Lease.ContainerID, r.Lease.IfName)
	}
	if r.Attachment != nil {
		fmt.Fprintf(w, "  gateway %s: the address of bridge %s on the node\n", r.Attachment.Gateway, r.Attachment.Bridge.Name)
	}

	fmt.Fprintln(w, "\nInterfaces")
	if a := r.Attachment; a == nil {
		fmt.Fprintln(w, "  no attachment record: OwlCNI does not know what it built for this pod")
	} else {
		tw := table(w)
		podState, hostState := "state unknown", "state unknown"
		if l := r.Live; l != nil {
			podState = yesNo(l.PodExists, yesNo(l.PodUp, "up", "DOWN"), yesNo(l.NetnsExists, "MISSING", "the pod's namespace is gone"))
			if l.PodExists {
				podState += ", " + strings.Join(l.PodAddresses, " ")
				podState += ", default route via " + yesNo(l.DefaultGateway != "", l.DefaultGateway, "NONE")
			}
			hostState = yesNo(l.HostExists, yesNo(l.HostUp, "up", "DOWN"), "MISSING")
			if l.HostExists {
				hostState += ", " + yesNo(l.HostMaster != "", "plugged into "+l.HostMaster, "NOT plugged into a bridge")
			}
		}
		fmt.Fprintf(tw, "  in the pod\t%s\t%s\t%s\n", a.Pod.Name, a.Pod.MAC, podState)
		fmt.Fprintf(tw, "  on the node\t%s\t%s\t%s\n", a.Host.Name, a.Host.MAC, hostState)
		fmt.Fprintf(tw, "  bridge\t%s\t%s\t%s\n", a.Bridge.Name, a.Bridge.MAC, "the pods' gateway, MTU "+fmt.Sprint(a.MTU))
		_ = tw.Flush()
		fmt.Fprintf(w, "  %s and %s are the two ends of one veth pair; namespace %s\n", a.Pod.Name, a.Host.Name, a.Netns)
	}

	fmt.Fprintf(w, "\nRoutes from %s to pods on other nodes%s\n", r.Node, moduleNote(r.Routes))
	tw := table(w)
	renderRoutes(tw, "  ", r.Routes)
	_ = tw.Flush()
	if len(r.Routes.Wanted)+len(r.Routes.Installed) == 0 {
		fmt.Fprintln(w, "  none: this is the only node")
	}

	fmt.Fprintln(w, "\nRecorded state and live state")
	switch {
	case r.Live == nil:
		fmt.Fprintln(w, "  the live state could not be read (see below)")
	case len(r.Differences) == 0:
		fmt.Fprintln(w, "  agree: the kernel has what OwlCNI recorded")
	default:
		fmt.Fprintf(w, "  %d difference(s). Deleting the pod makes OwlCNI build its network again.\n", len(r.Differences))
		for _, d := range r.Differences {
			fmt.Fprintf(w, "  - %s\n", d)
		}
	}

	fmt.Fprintln(w, "\nHow it was built")
	if len(r.Steps) == 0 {
		fmt.Fprintln(w, "  the node's event log has no ADD for this container any more")
	} else {
		renderSteps(w, r.Steps)
		fmt.Fprintf(w, "\nTrace %s\n", r.TraceID)
		fmt.Fprintf(w, "  %s/trace/%s\n", strings.TrimRight(jaegerURL, "/"), r.TraceID)
		fmt.Fprintln(w, "  (needs `make lab-observe` and, in another terminal,")
		fmt.Fprintln(w, "   kubectl -n owlcni-system port-forward deploy/jaeger 16686)")
	}

	for _, e := range r.Errors {
		fmt.Fprintf(w, "\nCould not read %s\n", e)
	}
}

// RenderDryRun prints what ADD would do for a new pod.
func RenderDryRun(w io.Writer, d api.DryRun) {
	fmt.Fprintf(w, "What ADD would do for a new pod %s on node %s\n", d.Pod, d.Node)
	fmt.Fprintln(w, "Nothing was changed: each step shows the state now and the state it would leave.")
	for i, e := range d.Steps {
		fmt.Fprintf(w, "\n%2d. %s   %s\n", i+1, e.Step, e.Object)
		fmt.Fprintf(w, "    now:   %s\n", compact(e.Before))
		fmt.Fprintf(w, "    then:  %s\n", compact(e.After))
	}
	fmt.Fprintln(w)
	if d.Error != nil {
		fmt.Fprintf(w, "ADD would fail (CNI error %d): %s\n", d.Error.Code, d.Error.Msg)
		if d.Error.Details != "" {
			fmt.Fprintf(w, "  %s\n", d.Error.Details)
		}
		return
	}
	var res struct {
		IPs []struct {
			Address string `json:"address"`
			Gateway string `json:"gateway"`
		} `json:"ips"`
	}
	if json.Unmarshal([]byte(d.Result), &res) == nil && len(res.IPs) > 0 {
		fmt.Fprintf(w, "The pod would get %s with the gateway %s.\n", res.IPs[0].Address, res.IPs[0].Gateway)
	}
}

// RenderLeases prints the pod addresses in use on the given nodes.
func RenderLeases(w io.Writer, states []api.State) {
	tw := table(w)
	fmt.Fprintln(tw, "NODE\tADDRESS\tPOD\tINTERFACE\tCONTAINER\tSINCE")
	total := 0
	for _, st := range states {
		for _, l := range st.Leases {
			id := l.ContainerID
			if len(id) > 12 {
				id = id[:12]
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", st.Node, l.IP, l.Pod, l.IfName, id, l.Time.UTC().Format(time.RFC3339))
			total++
		}
	}
	_ = tw.Flush()
	if total == 0 {
		fmt.Fprintln(w, "(no pod has an address from OwlCNI)")
	}
	for _, st := range states {
		// A lease without a record, or a record without a lease, is what a
		// crash in the middle of ADD or DEL leaves behind.
		leased, recorded := map[string]bool{}, map[string]bool{}
		for _, l := range st.Leases {
			leased[l.ContainerID+"/"+l.IfName] = true
		}
		for _, a := range st.Attachments {
			recorded[a.ContainerID+"/"+a.IfName] = true
			if !leased[a.ContainerID+"/"+a.IfName] {
				fmt.Fprintf(w, "%s: interface %s has a record but no lease\n", st.Node, a.Host.Name)
			}
		}
		for _, l := range st.Leases {
			if !recorded[l.ContainerID+"/"+l.IfName] {
				fmt.Fprintf(w, "%s: %s (%s) has a lease but no interface record\n", st.Node, l.IP, l.Pod)
			}
		}
		renderErrors(w, st)
	}
}

func renderErrors(w io.Writer, st api.State) {
	for _, e := range st.Errors {
		fmt.Fprintf(w, "%s: could not read %s\n", st.Node, e)
	}
}

// RenderRoutes prints every node's routes to the other nodes' pods and
// returns how many do not match what the cluster needs.
func RenderRoutes(w io.Writer, states []api.State) (problems int) {
	tw := table(w)
	fmt.Fprintln(tw, "NODE\tMODULE\tPOD RANGE\tNEXT HOP\tOF NODE\tSTATE")
	for _, st := range states {
		module := st.Routes.Module
		if module == "" {
			module = "?"
		}
		problems += renderRoutes(tw, st.Node+"\t"+module+"\t", st.Routes)
	}
	_ = tw.Flush()
	for _, st := range states {
		renderErrors(w, st)
	}
	if problems > 0 {
		fmt.Fprintf(w, "\n%d route(s) are not as they should be. The agent compares them every 30 seconds; if they stay wrong, read `make lab-logs`.\n", problems)
	}
	return problems
}

// RenderEvents prints events of several nodes in the order they happened.
func RenderEvents(w io.Writer, lists []api.Events, full bool) {
	type row struct {
		node string
		e    observe.Event
	}
	var rows []row
	for _, l := range lists {
		for _, e := range l.Events {
			rows = append(rows, row{l.Node, e})
		}
	}
	// RFC 3339 times in UTC sort as text.
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].e.Time < rows[j].e.Time })
	if len(rows) == 0 {
		fmt.Fprintln(w, "(no events match)")
		return
	}
	tw := table(w)
	fmt.Fprintln(tw, "TIME\tNODE\tTRACE\tVERB\tPOD\tSTEP\tOBJECT\tRESULT")
	for _, r := range rows {
		e := r.e
		trace := e.TraceID
		if len(trace) > 8 {
			trace = trace[:8]
		}
		t := e.Time
		if parsed, err := time.Parse(time.RFC3339Nano, e.Time); err == nil {
			t = parsed.UTC().Format("15:04:05.000")
		}
		result := e.Result
		if e.Error != "" {
			result += ": " + e.Error
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t, r.node, trace, e.Verb, e.Pod, e.Step, e.Object, result)
		if full {
			fmt.Fprintf(tw, "\t\t\t\t\t  before\t%s\n", compact(e.Before))
			fmt.Fprintf(tw, "\t\t\t\t\t  after\t%s\n", compact(e.After))
		}
	}
	_ = tw.Flush()
}
