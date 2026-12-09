package rag

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestQuery(t *testing.T) {
	ctx := context.Background()
	// id, err := AddChildChunk(ctx)
	// if err != nil {
	// 	panic(err)
	// }

	// fmt.Println(id)

	chunks, err := QueryChildChunk(ctx)
	if err != nil {
		panic(err)
	}

	for _, item := range chunks {
		fmt.Printf("%+v", item)
	}
}

func TestReadMD(t *testing.T) {
	file := filepath.Join("testdata", "travel_policy.md")
	f, err := os.Open(file)
	if err != nil {
		panic(err)
	}
	defer f.Close()

	bs, err := io.ReadAll(f)
	if err != nil {
		panic(err)
	}

	secs := SplitMarkdown(string(bs))
	fmt.Println(secs)
}


func TestChunk(t *testing.T) {
	file := filepath.Join("testdata", "travel_policy.md")
	f, err := os.Open(file)
	if err != nil {
		panic(err)
	}
	defer f.Close()

	bs, err := io.ReadAll(f)
	if err != nil {
		panic(err)
	}
	ChunkMarkdown("test", string(bs), 30, 5)
}
