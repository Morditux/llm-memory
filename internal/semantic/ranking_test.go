package semantic

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"testing"

	"github.com/Morditux/llm-memory/internal/store"
)

func BenchmarkCosineTopK(b *testing.B) {
	for _, n := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			rng := rand.New(rand.NewPCG(1, 2))
			vecs := make([]store.Vector, n)
			for i := range vecs {
				v := make([]float32, 256)
				for j := range v {
					v[j] = rng.Float32()
				}
				vecs[i] = store.Vector{ID: int64(i + 1), Values: v}
			}
			b.ReportAllocs()
			for b.Loop() {
				if got := rankByCosine(vecs[0].Values, vecs, DefaultMinScore, 30); len(got) != 30 || got[0].id != 1 {
					b.Fatal("bad ranking")
				}
			}
		})
	}
}

// Evaluate a small approximate index without changing production ranking.
// Eight pairwise projections assign each vector to a bucket. Probe that
// bucket and its eight Hamming-distance-one neighbors, then rerank exactly.
func BenchmarkBucketIndex(b *testing.B) {
	key := func(v []float32) byte {
		var k byte
		for i := range 8 {
			if v[i] > v[i+8] {
				k |= 1 << i
			}
		}
		return k
	}
	for _, n := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			rng := rand.New(rand.NewPCG(1, 2))
			makeVec := func() []float32 {
				v := make([]float32, 256)
				for i := range v {
					v[i] = rng.Float32()
				}
				return v
			}
			all := make([]store.Vector, n)
			var buckets [256][]store.Vector
			for i := range all {
				v := makeVec()
				all[i] = store.Vector{ID: int64(i + 1), Values: v}
				k := key(v)
				buckets[k] = append(buckets[k], all[i])
			}
			find := func(q []float32) []scored {
				k := key(q)
				candidates := append([]store.Vector(nil), buckets[k]...)
				for i := range 8 {
					candidates = append(candidates, buckets[k^(1<<i)]...)
				}
				return rankByCosine(q, candidates, DefaultMinScore, 30)
			}
			var hits int
			queries := make([][]float32, 10)
			for i := range queries {
				q := makeVec()
				queries[i] = q
				expected := map[int64]bool{}
				for _, r := range rankByCosine(q, all, DefaultMinScore, 30) {
					expected[r.id] = true
				}
				for _, r := range find(q) {
					if expected[r.id] {
						hits++
					}
				}
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				find(queries[i%len(queries)])
				i++
			}
			b.ReportMetric(float64(hits)/float64(len(queries)*30), "recall@30")
		})
	}
}

// A deterministic bilingual regression corpus. The fake embedder tests
// ranking and fusion independently of model downloads or network access.
func TestRetrievalCorpus(t *testing.T) {
	f := seed(t)
	e := New(f.st, &fakeEmbedder{model: "corpus"}, Options{})
	cases := []struct {
		query string
		want  int64
	}{
		{"postgres", f.pg.ID}, {"sgbd", f.pg.ID}, {"JSONB", f.pg.ID},
		{"docker", f.deploy.ID}, {"deploiement", f.deploy.ID}, {"hosting", f.deploy.ID},
		{"JWT", f.auth.ID}, {"login", f.auth.ID}, {"authentification", f.auth.ID},
		{"courtes", f.style.ID}, {"concise", f.style.ID}, {"cactus", f.x.ID},
	}
	var reciprocal float64
	for _, tc := range cases {
		hits := search(t, e, store.SearchQuery{Query: tc.query, Limit: 5})
		for i, r := range hits {
			if r.ID == tc.want {
				reciprocal += 1 / float64(1+i)
				break
			}
		}
		if len(hits) == 0 || hits[0].ID != tc.want {
			t.Errorf("%s: want #%d, got %v", tc.query, tc.want, ids(hits))
		}
	}
	t.Logf("MRR@5 = %.3f", reciprocal/float64(len(cases)))
}

func TestCosineTopKMatchesFullSort(t *testing.T) {
	rng := rand.New(rand.NewPCG(1234, 5678))
	q := []float32{1, 2, -1}
	var vs []store.Vector
	var expected []scored
	for i := range 500 {
		v := []float32{float32(rng.IntN(10)), float32(rng.IntN(10)), float32(rng.IntN(10))}
		id := int64(i + 1)
		vs = append(vs, store.Vector{ID: id, Values: v})
		if score := Cosine(q, v); score >= 0.3 {
			expected = append(expected, scored{id, score})
		}
	}
	sort.Slice(expected, func(i, j int) bool {
		a, b := expected[i], expected[j]
		if a.score == b.score {
			return a.id > b.id
		}
		return a.score > b.score
	})
	for _, limit := range []int{1, 10, 50, 1000} {
		got := rankByCosine(q, vs, 0.3, limit)
		if !slices.Equal(got, expected[:min(limit, len(expected))]) {
			t.Fatalf("top %d mismatch", limit)
		}
	}
}
