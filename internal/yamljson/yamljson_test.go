package yamljson

import "testing"

func TestConvert(t *testing.T) {
	for in, want := range map[string]string{
		`{"a":[],"b":{},"c":null,"d":true,"e":10,"f":"x: y"}`:        "---\na: []\nb: {}\nc: ~\nd: true\ne: 10\nf: \"x: y\"\n...\n",
		`{"l":[{"num":1,"v":[{"t":10,"m":["aa","bb"]}]},{"num":2}]}`: "---\nl:\n  - num: 1\n    v:\n      - t: 10\n        m:\n          - \"aa\"\n          - \"bb\"\n  - num: 2\n...\n",
		`{"bgp":{"65002":{"asn":65002},"10.0.0.1":null,"no":"<&>"}}`: "---\nbgp:\n  65002:\n    asn: 65002\n  \"10.0.0.1\": ~\n  \"no\": \"<&>\"\n...\n",
		`{"m":[[1,2],[]]}`: "---\nm:\n  -\n    - 1\n    - 2\n  - []\n...\n",
	} {
		got, err := Convert([]byte(in))
		if err != nil || string(got) != want {
			t.Errorf("%s:\n%s\nwant\n%s %v", in, got, want, err)
		}
	}
	if _, err := Convert([]byte(`{"a":`)); err == nil {
		t.Error("broken JSON must fail")
	}
}
