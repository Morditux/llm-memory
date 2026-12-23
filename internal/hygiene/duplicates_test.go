package hygiene

import (
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/Morditux/llm-memory/internal/semantic"
	"github.com/Morditux/llm-memory/internal/store"
)

func BenchmarkDuplicateReview(b *testing.B) {
	for _, n := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			ms := make([]store.Memory, n)
			for i := range ms {
				k := i
				if i%100 == 99 {
					k--
				}
				ms[i] = store.Memory{ID: int64(i + 1), Kind: store.KindDecision, Content: fmt.Sprintf("project service%d route%d schema%d rollout%d owner%d ticket%d", k%500, k%2000, k%3333, k%7001, k%1000, k)}
			}
			b.ReportAllocs()
			for b.Loop() {
				best := duplicateResults{limit: DefaultMaxDuplicates}
				if err := findDuplicates(b.Context(), "bench", ms, nil, DefaultMinSimilarity, DefaultMinLexical, &best); err != nil {
					b.Fatal(err)
				}
				best.trim()
				if best.total < n/100 {
					b.Fatal("missed duplicates")
				}
			}
		})
	}
}

func TestDuplicateCandidatesMatchExhaustive(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 5))
	ms := make([]store.Memory, 130)
	vectors := map[int64][]float32{}
	words := make([]map[string]bool, len(ms))
	for i := range ms {
		id := int64(len(ms) - i)
		m := store.Memory{ID: id, Kind: store.KindFact}
		for range rng.IntN(10) {
			m.Content += fmt.Sprintf(" word%d", rng.IntN(12))
		}
		if i%10 == 0 {
			m.Kind = store.KindHandoff
		}
		if i%3 == 0 {
			vectors[id] = []float32{rng.Float32(), rng.Float32()}
		}
		ms[i] = m
		words[i] = store.SignificantWords(m.Content)
	}
	for _, threshold := range []float64{0.1, 0.5, 0.65, 0.8, 1} {
		got, want := duplicateResults{limit: 31}, duplicateResults{limit: 31}
		if err := findDuplicates(t.Context(), "ns", ms, vectors, 0.82, threshold, &got); err != nil {
			t.Fatal(err)
		}
		for i, a := range ms {
			for j, b := range ms[:i] {
				if a.Kind == store.KindHandoff || b.Kind == store.KindHandoff {
					continue
				}
				lex := diceSimilarity(words[i], words[j])
				var sem float64
				if vectors[a.ID] != nil && vectors[b.ID] != nil {
					sem = semantic.Cosine(vectors[a.ID], vectors[b.ID])
				}
				method := ""
				switch {
				case lex >= threshold && sem >= 0.82:
					method = "both"
				case lex >= threshold:
					method = "lexical"
				case sem >= 0.82:
					method = "semantic"
				default:
					continue
				}
				score := lex
				if method == "semantic" || method == "both" && sem > lex {
					score = sem
				}
				want.total++
				want.pairs = append(want.pairs, DuplicatePair{Namespace: "ns", A: refOf(a), B: refOf(b), Method: method, Similarity: math.Round(score*1000) / 1000})
			}
		}
		got.trim()
		want.trim()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("threshold %v: got %d want %d or top pairs differ", threshold, got.total, want.total)
		}
	}
}
