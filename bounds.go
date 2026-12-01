package main

import (
	"strings"
	"time"
)

func (a *diagnostics) bounds(v value, k string, required bool) bool {
	allowed := "min max"
	if k == "dateRange" {
		allowed += " before after"
	}
	min, hasMin := v.members["min"]
	max, hasMax := v.members["max"]
	usable := v.unknownKeys || hasMin && min.kind != "null" || hasMax && max.kind != "null"
	var missing []string
	if required && !usable {
		missing = []string{"a non-null min or max"}
	}
	if !a.checkMembers(v, k, allowed, missing) {
		return true
	}
	if k == "dateRange" {
		for _, alias := range []string{"before", "after"} {
			a.expect(v.get(alias), "string number null", k+"."+alias)
		}
	}
	beforeEndpoints := len(*a)
	wholeCount := k == "size" || strings.HasPrefix(k, "assetImageDimensions.")
	var dates [2]dateBound
	for i, name := range []string{"min", "max"} {
		bound, ok := v.members[name]
		if !ok || bound.kind == "null" {
			continue
		}
		if k == "dateRange" {
			dates[i] = a.date(bound, k+"."+name)
			continue
		}
		if a.expect(bound, "number", k+"."+name) && wholeCount && (bound.number.Sign() < 0 || !bound.number.IsInt()) {
			a.report(bound.at, "%s.%s must be a nonnegative integer", k, name)
		}
	}
	if len(*a) != beforeEndpoints {
		return usable
	}
	reversed := min.number != nil && max.number != nil && min.number.Cmp(max.number) > 0
	if k == "dateRange" && min.kind == "string" && max.kind == "string" {
		start, end := dates[0], dates[1]
		switch {
		case start.hasTime && end.hasTime:
			reversed = start.instant.After(end.instant)
		case !start.hasZone && !end.hasZone:
			// ISO calendar components sort chronologically. A shared prefix
			// leaves the order unresolved at the shorter endpoint's precision.
			reversed = min.str > max.str && !strings.HasPrefix(min.str, max.str)
		}
	}
	if reversed {
		a.report(max.placement(max.at), "%s.max must be at least min", k)
	}
	return usable
}

type dateBound struct {
	instant time.Time
	hasTime bool
	hasZone bool
}

func (a *diagnostics) date(v value, label string) dateBound {
	if !a.expect(v, "string number null", label) || v.kind != "string" {
		return dateBound{}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05", "2006-01-02T15:04", time.DateOnly, "2006-01", "2006"} {
		t, err := time.Parse(layout, v.str)
		if err != nil {
			continue
		}
		// time.Parse accepts a one-digit hour even with the 15 layout.
		hasTime := strings.Contains(layout, "T")
		if hasTime && v.str[len("2006-01-02T15")] != ':' {
			break
		}
		hasZone := strings.Contains(layout, "Z")
		if hasZone && !strings.HasSuffix(v.str, "Z") {
			// time.Parse accepts 24 offset hours and normalizes 60 offset minutes.
			offset := v.str[len(v.str)-len("+00:00"):]
			if offset[1:3] > "23" || offset[4:] > "59" {
				break
			}
		}
		return dateBound{instant: t, hasTime: hasTime, hasZone: hasZone}
	}
	a.report(v.at, "%s must contain an ISO date or timestamp", label)
	return dateBound{}
}
