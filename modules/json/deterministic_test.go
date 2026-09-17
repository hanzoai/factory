package json

import "testing"

// A map encodes the same way every time, because bytes that vary are a blob
// that changes when nothing did — see the Cargo index.
func TestAMapEncodesTheSameWayTwice(t *testing.T) {
	m := map[string][]string{"a": {"1"}, "b": {"2"}, "c": {"3"}, "d": {"4"}, "e": {"5"}, "f": {"6"}, "g": {"7"}, "h": {"8"}}
	first, err := Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		again, err := Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if string(again) != string(first) {
			t.Fatalf("two encodings of one map differ:\n%s\n%s", first, again)
		}
	}
}
