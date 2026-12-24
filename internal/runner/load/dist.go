package load

import (
	"fmt"
	mrand "math/rand/v2"
	"strconv"
	"strings"
)

// SizeRange 는 값 크기의 구간 하나이다. Weight 는 다른 구간과 견준 비율이다.
type SizeRange struct{ Weight, Min, Max int }

// parseSizes 는 "40:1-256,30:257-1024" 형식을 읽는다. 구간은 작은 것부터 겹치지 않게 적는다.
func parseSizes(v string) ([]SizeRange, error) {
	if v == "" {
		return nil, nil
	}
	bad := fmt.Errorf("sizes 는 비율:최소-최대 를 작은 구간부터 쉼표로 이은 것이다")
	var ranges []SizeRange
	last := -1
	for part := range strings.SplitSeq(v, ",") {
		weight, span, ok1 := strings.Cut(part, ":")
		low, high, ok2 := strings.Cut(span, "-")
		w, e1 := strconv.Atoi(weight)
		a, e2 := strconv.Atoi(low)
		b, e3 := strconv.Atoi(high)
		if !ok1 || !ok2 || e1 != nil || e2 != nil || e3 != nil || w <= 0 || a <= last || b < a {
			return nil, bad
		}
		ranges, last = append(ranges, SizeRange{w, a, b}), b
	}
	return ranges, nil
}

// parseHot 은 "80:20"(요청의 80% 가 키의 20% 에 몰림)을 읽는다.
func parseHot(v string) (ops, keys int, err error) {
	if v == "" {
		return 0, 0, nil
	}
	a, b, ok := strings.Cut(v, ":")
	ops, e1 := strconv.Atoi(a)
	keys, e2 := strconv.Atoi(b)
	if !ok || e1 != nil || e2 != nil || ops <= 0 || ops >= 100 || keys <= 0 || keys >= 100 {
		return 0, 0, fmt.Errorf("hot 은 요청비율:키비율 이며 각각 1~99 이다")
	}
	return ops, keys, nil
}

// sizeFor 는 난수 n 으로 구간과 그 안의 크기를 정한다.
func (c Config) sizeFor(n uint64) int {
	if len(c.Sizes) == 0 {
		return c.Size
	}
	total := 0
	for _, r := range c.Sizes {
		total += r.Weight
	}
	pick := int(n % uint64(total))
	for _, r := range c.Sizes {
		if pick < r.Weight {
			return r.Min + int((n>>32)%uint64(r.Max-r.Min+1))
		}
		pick -= r.Weight
	}
	return c.Size // 닿지 않는다
}

// keySize 는 키마다 정해진 값 크기이다. 채우기와 갱신이 같은 크기를 써서 다시 실행해도 분포가 유지된다.
func (c Config) keySize(i int) int {
	n := uint64(i) + 0x9e3779b97f4a7c15 // splitmix64
	n = (n ^ n>>30) * 0xbf58476d1ce4e5b9
	n = (n ^ n>>27) * 0x94d049bb133111eb
	return c.sizeFor(n ^ n>>31)
}

// bucket 은 크기가 속한 구간의 번호이다.
func (c Config) bucket(size int) int {
	for i, r := range c.Sizes {
		if size <= r.Max {
			return i
		}
	}
	return len(c.Sizes) - 1
}

// 자주 읽는 키를 키 공간에 흩어 놓는 곱수(소수). 앞쪽 키만 고르면 DB 에서도 모여 있어 실제보다 유리해진다.
const scatter = 2654435761

// pickKey 는 조회·갱신할 항목을 고른다.
func (c Config) pickKey() int {
	if c.HotOps == 0 {
		return mrand.IntN(c.Keys)
	}
	hot := max(1, c.Keys*c.HotKeys/100)
	j := mrand.IntN(hot)
	if mrand.IntN(100) >= c.HotOps && hot < c.Keys {
		j = hot + mrand.IntN(c.Keys-hot)
	}
	return int(uint64(j) * scatter % uint64(c.Keys))
}

// valueCap 은 보낼 수 있는 가장 큰 값의 크기이다.
func (c Config) valueCap() int {
	if len(c.Sizes) == 0 {
		return c.Size
	}
	return c.Sizes[len(c.Sizes)-1].Max
}
