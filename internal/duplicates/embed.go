package duplicates

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
	"github.com/bperin/go-hygiene/internal/embed"
)

// AttachEmbeddings computes optional cosine similarity between each pair's source text.
func AttachEmbeddings(ctx context.Context, repo string, client *embed.Client, pairs []Pair) error {
	if client == nil || len(pairs) == 0 {
		return nil
	}
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		return err
	}
	inputs, idxMap, err := collectPairTexts(absRepo, pairs)
	if err != nil {
		return err
	}
	vecs, err := client.Embed(ctx, inputs)
	if err != nil {
		return err
	}
	for i := range pairs {
		ia := idxMap[funcKey(pairs[i].A)]
		ib := idxMap[funcKey(pairs[i].B)]
		sim := embed.CosineSimilarity(vecs[ia], vecs[ib])
		pairs[i].EmbedSimilarity = &sim
	}
	return nil
}

func funcKey(ref FuncRef) string {
	return fmt.Sprintf("%s:%d:%d", ref.Path, ref.StartLine, ref.EndLine)
}

func collectPairTexts(absRepo string, pairs []Pair) ([]string, map[string]int, error) {
	fileCache := make(map[string][]string)
	idxMap := make(map[string]int)
	var inputs []string
	for _, p := range pairs {
		for _, ref := range []FuncRef{p.A, p.B} {
			k := funcKey(ref)
			if _, ok := idxMap[k]; ok {
				continue
			}
			text, err := readExcerpt(absRepo, ref, fileCache)
			if err != nil {
				return nil, nil, err
			}
			idxMap[k] = len(inputs)
			inputs = append(inputs, text)
		}
	}
	return inputs, idxMap, nil
}

func readExcerpt(absRepo string, ref FuncRef, fileCache map[string][]string) (string, error) {
	lines, ok := fileCache[ref.Path]
	if !ok {
		data, err := os.ReadFile(filepath.Join(absRepo, filepath.FromSlash(ref.Path)))
		if err != nil {
			return "", err
		}
		lines = strings.Split(string(data), "\n")
		fileCache[ref.Path] = lines
	}
	start := ref.StartLine - 1
	if start < 0 {
		start = 0
	}
	end := ref.EndLine
	if end > len(lines) {
		end = len(lines)
	}
	if start >= end {
		return ref.Name, nil
	}
	snippet := strings.Join(lines[start:end], "\n")
	if len(snippet) > constants.EmbedExcerptLimit {
		snippet = snippet[:constants.EmbedExcerptLimit]
	}
	return snippet, nil
}
