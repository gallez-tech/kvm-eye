package vision

import (
	"os"
	"testing"
)

// KVE_A and KVE_B: two JPEG files to compare (manual check).
func TestCompareFiles(t *testing.T) {
	a, b := os.Getenv("KVE_A"), os.Getenv("KVE_B")
	if a == "" || b == "" {
		t.Skip("set KVE_A and KVE_B")
	}
	ia, _ := os.ReadFile(a)
	ib, _ := os.ReadFile(b)
	s, err := Compare(ia, ib)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", s)
}
