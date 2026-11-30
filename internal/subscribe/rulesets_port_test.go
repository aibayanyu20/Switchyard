package subscribe

import "testing"

// decompiled .srs prints one-element lists as scalars
func TestHeadlessRuleScalarPort(t *testing.T) {
	src, err := ParseRuleSetSource([]byte(`{"version":3,"rules":[{"domain_suffix":"x.com","port":443},{"port":[80,8080]},{"domain":"a","process_name":"b"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	r := src.Rules
	if len(r) != 3 || len(r[0].Port) != 1 || r[0].Port[0] != 443 || r[0].DomainSuffix[0] != "x.com" || len(r[1].Port) != 2 {
		t.Fatalf("%+v", r)
	}
	if len(r[0].Other) != 0 || r[2].Other["process_name"] == nil {
		t.Fatalf("other: %+v / %+v", r[0].Other, r[2].Other)
	}
}
