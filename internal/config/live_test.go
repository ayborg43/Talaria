package config

import (
	"path/filepath"
	"sync"
	"testing"
)

// Saving a price, a limit or a profile while background work reads them, and while the file is written, must not
// stop the process (Go does when a map is read and written at once). Run with -race to see a missed lock.
func TestSettingsCanChangeWhileTheyAreRead(t *testing.T) {
	c := &Config{}
	path := filepath.Join(t.TempDir(), "config.json")
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(3)
		go func() {
			defer wg.Done()
			for j := range 200 {
				c.SetPrice("p", ModelPrice{In: float64(j)}, j%3 != 0)
				c.SetSpendLimits(float64(i), float64(j))
			}
		}()
		go func() {
			defer wg.Done()
			for range 200 {
				c.Price("p")
				c.SpendLimits()
			}
		}()
		go func() {
			defer wg.Done()
			for range 20 {
				_ = Write(path, c)
			}
		}()
	}
	wg.Wait()
	c.SetPrice("q", ModelPrice{In: 1, Out: 2}, true)
	if in, out, ok := c.Price("q"); !ok || in != 1 || out != 2 {
		t.Fatal(in, out, ok)
	}
	c.SetPrice("q", ModelPrice{}, false)
	if _, _, ok := c.Price("q"); ok {
		t.Fatal("forgotten")
	}
}
