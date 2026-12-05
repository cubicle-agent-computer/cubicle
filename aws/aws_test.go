package aws

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// AWS's published SigV4 test suite, "get-vanilla" and "get-vanilla-query-order-key-case".
func TestSigV4Vectors(t *testing.T) {
	cr := Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}
	now := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	for _, tc := range []struct{ url, want string }{
		{"https://example.amazonaws.com/", "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"},
		{"https://example.amazonaws.com/?Param2=value2&Param1=value1", "b97d918cfa904a5beff61c982a1b6f458b799221646efd99d3219ec94cdf2500"},
	} {
		req, _ := http.NewRequest("GET", tc.url, nil)
		Sign(req, nil, "service", "us-east-1", cr, now)
		got := req.Header.Get("Authorization")
		if !strings.HasSuffix(got, "Signature="+tc.want) || !strings.Contains(got, "SignedHeaders=host;x-amz-date,") {
			t.Errorf("%s:\n got %s\nwant signature %s", tc.url, got, tc.want)
		}
	}
}

func TestURIEncode(t *testing.T) {
	if got := uriEncode("audit/sbx-1/000001 a+b.jsonl", true); got != "audit/sbx-1/000001%20a%2Bb.jsonl" {
		t.Fatal(got)
	}
}
