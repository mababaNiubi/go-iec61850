// SPDX-License-Identifier: GPL-3.0-or-later
package scl

import (
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/mababaNiubi/go-iec61850/data"
	"github.com/mababaNiubi/go-iec61850/goose"
	"github.com/mababaNiubi/go-iec61850/mms"
)

func (d *IED) configureCommunication(ap accessPoint, options DeviceOptions) error {
	var cap *connection
	for i := range d.system.doc.Connections {
		p := &d.system.doc.Connections[i]
		if p.IED != d.name || p.AP != d.ap {
			continue
		}
		if cap != nil {
			return fmt.Errorf("ambiguous ConnectedAP on multiple subnetworks")
		}
		cap = p
	}
	var routes = map[[2]string]gse{}
	if cap != nil {
		p, err := parameters(cap.Address)
		if err != nil {
			return err
		}
		if err = d.configureEndpoint(p); err != nil {
			return err
		}
		for _, g := range cap.GSE {
			k := [2]string{g.LD, g.Block}
			if _, ok := routes[k]; ok {
				return fmt.Errorf("duplicate GSE address %s/%s", g.LD, g.Block)
			}
			routes[k] = g
		}
	}
	for _, ld := range ap.Server.Devices {
		for _, ln := range append([]logicalNode{ld.Zero[0]}, ld.Nodes...) {
			for _, set := range ln.Sets {
				if err := d.addSet(ld.Inst, ln.name(), set); err != nil {
					return err
				}
			}
			for _, b := range ln.Blocks {
				if ln.name() != "LLN0" {
					return fmt.Errorf("GSEControl %s must belong to LLN0", b.Name)
				}
				k := [2]string{ld.Inst, b.Name}
				g, ok := routes[k]
				var err error
				routable := options.AllowRoutableStreams && (b.Protocol != nil && strings.TrimSpace(*b.Protocol) == "R-GOOSE" ||
					b.Protocol == nil && !hasMACParameter(g.Address))
				switch {
				case routable:
					err = d.addPDUStream(ld.Inst, b, g)
				case !ok:
					return fmt.Errorf("GSEControl %s/%s has no matching Communication/GSE", ld.Inst, b.Name)
				default:
					err = d.addStream(ld.Inst, b, g)
				}
				if err != nil {
					return fmt.Errorf("GSEControl %s/%s: %w", ld.Inst, b.Name, err)
				}
				delete(routes, k)
			}
		}
	}
	for k := range routes {
		return fmt.Errorf("Communication/GSE %s/%s has no matching GSEControl", k[0], k[1])
	}
	for _, ld := range ap.Server.Devices {
		if err := d.addSettings(ld.Inst, ld.Zero[0].Settings); err != nil {
			return err
		}
		for _, ln := range append([]logicalNode{ld.Zero[0]}, ld.Nodes...) {
			for _, block := range ln.Reports {
				if err := d.addReports(ld.Inst, ln.name(), block); err != nil {
					return err
				}
			}
		}
	}
	if err := d.addSVCBs(options); err != nil {
		return err
	}
	return d.loadSettingInitial()
}

func (d *IED) addSet(ld, ln string, s setXML) error {
	name := mms.DomainName(d.domains[ld], ln+"$"+s.Name)
	if !identifier(s.Name) || !data.ValidIdentifier(name.Item) || len(s.Members) == 0 || len(s.Members) > 4096 {
		return fmt.Errorf("invalid static dataset %s", name)
	}
	if _, exists := d.sets[name]; exists {
		return fmt.Errorf("duplicate dataset %s", name)
	}
	set := mms.NamedList{Name: name}
	for i, m := range s.Members {
		if m.LD == "" || m.Class == "" || m.DO == "" {
			return fmt.Errorf("dataset %s FCDA %d requires an explicit target", name, i)
		}
		path := m.DO
		if m.DA != "" {
			path += "." + m.DA
		}
		access, err := d.memberAccess(m, path)
		if err != nil {
			return fmt.Errorf("dataset %s FCDA %d: %w", name, i, err)
		}
		set.Variables = append(set.Variables, access)
	}
	d.sets[name] = set
	return nil
}

func parameters(params []param) (map[string]string, error) {
	result := make(map[string]string, len(params))
	for _, p := range params {
		if _, ok := result[p.Type]; ok {
			return nil, fmt.Errorf("duplicate Address/P %s", p.Type)
		}
		result[p.Type] = strings.TrimSpace(p.Text)
	}
	return result, nil
}

func hasMACParameter(params []param) bool {
	for _, p := range params {
		if p.Type == "MAC-Address" {
			return true
		}
	}
	return false
}
func milliseconds(t *timing, fallback time.Duration) (time.Duration, error) {
	if t == nil {
		return fallback, nil
	}
	if t.Unit != "" && t.Unit != "s" || t.Multiplier != "" && t.Multiplier != "m" {
		return 0, fmt.Errorf("GSE time must be in milliseconds")
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(t.Text), 64)
	if err != nil || math.IsNaN(n) || n < 1 || n > float64(24*time.Hour/time.Millisecond) {
		return 0, fmt.Errorf("unsupported GSE time %q ms", t.Text)
	}
	return time.Duration(n * float64(time.Millisecond)), nil
}
func (d *IED) addStream(ld string, b blockXML, g gse) error {
	if b.Protocol != nil || b.Security != "" && b.Security != "None" {
		return fmt.Errorf("requires ordinary Layer 2 GOOSE")
	}
	stream, err := d.buildStream(ld, b, g)
	if err != nil {
		return err
	}
	p, err := parameters(g.Address)
	if err != nil {
		return err
	}
	mac, err := net.ParseMAC(p["MAC-Address"])
	if err != nil || len(mac) != 6 || mac[0] != 1 || mac[1] != 0x0c || mac[2] != 0xcd || mac[3] != 1 || mac[4] > 1 {
		return fmt.Errorf("invalid GOOSE multicast MAC %q", p["MAC-Address"])
	}
	app, err := strconv.ParseUint(p["APPID"], 16, 16)
	if err != nil || app > 0x3fff {
		return fmt.Errorf("invalid hexadecimal GOOSE APPID %q", p["APPID"])
	}
	var vlan *goose.VLAN
	vid, hasVID := p["VLAN-ID"]
	pcp, hasPCP := p["VLAN-PRIORITY"]
	if hasVID || hasPCP {
		vlan = &goose.VLAN{Priority: 4}
		if hasVID {
			v, e := strconv.ParseUint(vid, 16, 12)
			if e != nil || v >= 4095 {
				return fmt.Errorf("invalid hexadecimal VLAN-ID %q", vid)
			}
			vlan.ID = uint16(v)
		}
		if hasPCP {
			v, e := strconv.ParseUint(pcp, 10, 3)
			if e != nil {
				return fmt.Errorf("invalid VLAN priority %q", pcp)
			}
			vlan.Priority = uint8(v)
		}
	}
	stream.frame.Destination, stream.frame.APPID, stream.frame.VLAN = [6]byte(mac), uint16(app), vlan
	if _, err := stream.NewSubscriber(); err != nil {
		return err
	}
	d.streams[stream.name] = stream
	return d.addGoCB(stream.name, stream)
}

func (d *IED) addPDUStream(ld string, b blockXML, g gse) error {
	if b.Security != "" && b.Security != "None" && b.Security != "Signature" {
		return fmt.Errorf("R-GOOSE requires a supported signature-only profile")
	}
	stream, err := d.buildStream(ld, b, g)
	if err != nil {
		return err
	}
	params, err := parameters(g.Address)
	if err != nil {
		return err
	}
	if app, ok := params["APPID"]; ok {
		id, err := strconv.ParseUint(app, 16, 16)
		if err != nil {
			return fmt.Errorf("invalid hexadecimal GOOSE APPID")
		}
		stream.frame.APPID = uint16(id)
	}
	if _, err := stream.NewPDUSubscriber(false); err != nil {
		return err
	}
	if d.pduStreams == nil {
		d.pduStreams = make(map[mms.ObjectName]*Stream)
	}
	d.pduStreams[stream.name] = stream
	return nil
}

func (d *IED) buildStream(ld string, b blockXML, g gse) (*Stream, error) {
	if !identifier(b.Name) || b.Type != "" && b.Type != "GOOSE" || b.Fixed {
		return nil, fmt.Errorf("requires an ordinary BER GOOSE control block")
	}
	if b.Revision == 0 {
		return nil, fmt.Errorf("a positive confRev is required")
	}
	domain := d.domains[ld]
	n := mms.DomainName(domain, "LLN0$GO$"+b.Name)
	if d.streams[n] != nil || d.pduStreams[n] != nil {
		return nil, fmt.Errorf("duplicate GOOSE control block %s", n)
	}
	set, ok := d.sets[mms.DomainName(domain, "LLN0$"+b.Set)]
	if !ok {
		return nil, fmt.Errorf("dataset %q not found in LLN0", b.Set)
	}
	if len(set.Variables) > goose.MaxDataSetEntries {
		return nil, fmt.Errorf("dataset exceeds the GOOSE entry limit")
	}
	minTime, err := milliseconds(g.Min, 4*time.Millisecond)
	if err != nil {
		return nil, err
	}
	maxTime, err := milliseconds(g.Max, time.Second)
	if err != nil {
		return nil, err
	}
	if minTime > maxTime {
		return nil, fmt.Errorf("MinTime exceeds MaxTime")
	}
	stream := &Stream{ied: d, name: n, set: set, minTime: minTime, maxTime: maxTime}
	stream.enabled.Store(true)
	stream.frame.PDU = goose.PDU{GoCBRef: n.String(), DataSet: set.Name.String(), GoID: b.GoID, ConfRev: b.Revision}
	for _, v := range set.Variables {
		spec, err := mms.SelectedType(d.types[v.Name], v.Selection)
		if err != nil {
			return nil, err
		}
		stream.types = append(stream.types, spec)
	}
	return stream, nil
}
