package commands

import (
	"reflect"
	"testing"
)

func TestReportParsing(t *testing.T) {
	for _, test := range []struct {
		input, name string
		args        map[string]string
	}{
		{"DTX 20240101", "DTX", map[string]string{"date": "20240101"}},
		{"FXTX USD.JPY", "FXTX", map[string]string{"ccy_pair": "USD.JPY"}},
	} {
		name, args, err := Parse(test.input)
		if err != nil {
			t.Errorf("Parse(%q): %v", test.input, err)
			continue
		}
		if name != test.name || !reflect.DeepEqual(args, test.args) {
			t.Errorf("Parse(%q)=(%s,%v), want (%s,%v)", test.input, name, args, test.name, test.args)
		}
	}
	for _, test := range []struct {
		input string
		want  map[string]string
	}{
		{"FXTX USD.JPY HKD.CNY", map[string]string{"ccy_pair": "HKD.CNY"}},
	} {
		_, got, err := Parse(test.input)
		if err != nil || !reflect.DeepEqual(got, test.want) {
			t.Errorf("Parse(%q)=(%v,%v), want %v", test.input, got, err, test.want)
		}
	}
}
