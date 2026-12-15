package gokeepasslib

import (
	"encoding/xml"
	"testing"
)

func TestInitializeHistoryLimitsDistinguishesMissingAndExplicitZero(t *testing.T) {
	for _, test := range []struct {
		name string
		xml  string
		want int64
	}{
		{name: "missing", xml: `<KeePassFile><Meta /></KeePassFile>`, want: -1},
		{name: "explicit zero", xml: `<KeePassFile><Meta><HistoryMaxItems>0</HistoryMaxItems><HistoryMaxSize>0</HistoryMaxSize></Meta></KeePassFile>`, want: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			content := new(DBContent)
			initializeHistoryLimits(content)
			if err := xml.Unmarshal([]byte(test.xml), content); err != nil {
				t.Fatal(err)
			}
			if content.Meta.HistoryMaxItems != test.want || content.Meta.HistoryMaxSize != test.want {
				t.Fatalf("limits = (%d, %d), want (%d, %d)", content.Meta.HistoryMaxItems, content.Meta.HistoryMaxSize, test.want, test.want)
			}
		})
	}
}
