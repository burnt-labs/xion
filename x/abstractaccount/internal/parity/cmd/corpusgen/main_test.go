package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
)

// TestCommittedCorpusIsCurrent regenerates the synthetic corpus and compares
// it with the committed file, so a generator change cannot land without the
// corpus it produces.
func TestCommittedCorpusIsCurrent(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, run(&buf))

	committed, err := os.ReadFile(filepath.Join(parity.CorpusDir(), "synthetic.jsonl"))
	require.NoError(t, err)
	require.True(t, bytes.Equal(committed, buf.Bytes()),
		"testdata/corpus/synthetic.jsonl is stale: go run ./x/abstractaccount/internal/parity/cmd/corpusgen > x/abstractaccount/internal/parity/testdata/corpus/synthetic.jsonl")
}

func TestGeneratorIsDeterministic(t *testing.T) {
	var a, b bytes.Buffer
	require.NoError(t, run(&a))
	require.NoError(t, run(&b))
	require.Equal(t, a.Bytes(), b.Bytes())

	cases, err := parity.ReadCorpus(&a, "generated")
	require.NoError(t, err)
	perPair := map[[2]string][2]int{}
	for _, c := range cases {
		code := c.ID[:bytes.IndexByte([]byte(c.ID), ':')]
		k := [2]string{code, c.Kind}
		v := perPair[k]
		if c.Expect == parity.ExpectAccept {
			v[0]++
		} else {
			v[1]++
		}
		perPair[k] = v
	}
	for k, v := range perPair {
		require.Positive(t, v[1], "%s/%s has no reject case", k[0], k[1])
		if v[0] == 0 && k[1] != "Envelope" {
			// a kind the deployed code never accepts is recorded in contractVerdicts
			_, listed := contractVerdicts[k[0]+":"+strings.ToLower(k[1])+":valid"]
			require.True(t, listed, "%s/%s has no accept case and is not in contractVerdicts", k[0], k[1])
		}
	}
}

func TestHexBytesRejectsOddInput(t *testing.T) {
	_, err := hexBytes("0g")
	require.Error(t, err)
}
