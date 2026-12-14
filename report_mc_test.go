package main

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// KJ_SHARD=<shard.json.gz> go test -run TestReportMC -v  – prints what the statistics page shows
func TestReportMC(t *testing.T) {
	p := os.Getenv("KJ_SHARD")
	if p == "" {
		t.Skip()
	}
	db, err := loadMarketDBFile(p)
	if err != nil {
		t.Fatal(err)
	}
	ma := analyse(db)
	fmt.Printf("excluded %v\nduplicates %d, reposts %d\n", ma.excluded, ma.dups, ma.relists)
	now := time.Date(2026, 12, 14, 16, 0, 0, 0, time.Local)
	show := func(mk, md, seg string) {
		v := db.View(mk, md, StatFilter{Segment: seg}, 30, now)
		fmt.Printf("%-16s %-10s %-8s for sale %4d median %7.0f | mix %v | excl %v dups %d | km %v\n", mk, md, seg, v.ActiveNow, v.MedianNow, v.Mix, v.Excluded, v.Dups, v.KmBands)
		fmt.Printf("      kept by age %v\n", v.KeptByAge)
		if len(v.Top) > 3 {
			fmt.Printf("      top %v\n", v.Top[:3])
		}
	}
	for _, seg := range []string{"all", "new", "used", "private", "dealer"} {
		show("", "", seg)
	}
	show("yamaha", "f:mt07", "used")
	show("yamaha", "f:mt07", "private")
	show("ktm", "f:125duke", "new")
}
