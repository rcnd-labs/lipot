package load

import "testing"

func TestSizes(t *testing.T) {
	ranges, err := parseSizes("40:1-256,30:257-1024,20:1025-4096,10:4097-32768")
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Sizes: ranges}
	const n = 100000
	count := make([]int, len(ranges))
	for i := range n {
		size := c.keySize(i)
		if size < 1 || size > 32768 || size != c.keySize(i) {
			t.Fatalf("key %d: %d", i, size)
		}
		count[c.bucket(size)]++
	}
	for i, r := range ranges {
		if got := count[i] * 100 / n; got < r.Weight-2 || got > r.Weight+2 {
			t.Errorf("%d~%d: %d%%, want %d%%", r.Min, r.Max, got, r.Weight)
		}
	}
	if c.valueCap() != 32768 {
		t.Error(c.valueCap())
	}
	for _, bad := range []string{"1-2", "0:1-2", "1:2-1", "1:1-10,1:10-20"} {
		if _, err := parseSizes(bad); err == nil {
			t.Errorf("%q 는 오류여야 한다", bad)
		}
	}
}

func TestHot(t *testing.T) {
	ops, keys, err := parseHot("90:10")
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Keys: 1000, HotOps: ops, HotKeys: keys}
	const n = 100000
	count := make([]int, c.Keys)
	for range n {
		count[c.pickKey()]++
	}
	hot := 0
	for j := range 100 { // 흩어 놓은 자주 읽는 키
		hot += count[uint64(j)*scatter%uint64(c.Keys)]
	}
	if got := hot * 100 / n; got < 88 || got > 92 {
		t.Errorf("자주 읽는 키의 요청 %d%%, want 90%%", got)
	}
	for _, bad := range []string{"90", "100:10", "90:0"} {
		if _, _, err := parseHot(bad); err == nil {
			t.Errorf("%q 는 오류여야 한다", bad)
		}
	}
}
