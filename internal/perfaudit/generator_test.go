package perfaudit

import "testing"

func TestDeterminism(t *testing.T) {
	a, b := New(Config{Seed: 42, Size: 160, MultilineEvery: 5}), New(Config{Seed: 42, Size: 160, MultilineEvery: 5})
	for i := 0; i < 100; i++ {
		x, y := a.Event(i), b.Event(i)
		if x.Message != y.Message || x.Level != y.Level || !x.Timestamp.Equal(y.Timestamp) {
			t.Fatal(i)
		}
	}
}
