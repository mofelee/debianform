package plan

import (
	"bytes"
	"testing"
)

// The offline plan shows that the link is deleted, and replaces the
// reconfigure of the same link instead of listing both.
func TestNetworkdRecreateOfflinePlanTextGolden(t *testing.T) {
	doc := planFixture(t, "../testdata/fixtures/networkd-recreate.dbf.hcl", Options{})
	var out bytes.Buffer
	PrintText(&out, doc)
	assertGolden(t, "../testdata/plan/networkd-recreate.golden.txt", out.String())
}
