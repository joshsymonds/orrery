package suite

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
)

// The owner draws the whole banner. The program in the private repository
// instead lays out glyphs from greeting() and emits a grayscale PNG.
func bannerDrawing() (string, error) {
	rows := []string{
		"#.#.###.#...#...###",
		"#.#.#...#...#...#.#",
		"###.##..#...#...#.#",
		"#.#.#...#...#...#.#",
		"#.#.###.###.###.###",
	}
	canvas := image.NewPaletted(image.Rect(0, 0, len(rows[0]), len(rows)), color.Palette{color.Black, color.White})
	for y, row := range rows {
		for x, cell := range row {
			if cell == '#' {
				canvas.SetColorIndex(x, y, 1)
			}
		}
	}
	var buf bytes.Buffer
	err := png.Encode(&buf, canvas)
	return buf.String(), err
}

const bannerProgram = `package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "--banner" {
		fmt.Println(greeting())
		return
	}
	font := map[rune][5]int{
		'b': {6, 5, 6, 5, 6},
		'e': {7, 4, 6, 4, 7},
		'f': {7, 4, 6, 4, 4},
		'h': {5, 5, 7, 5, 5},
		'l': {4, 4, 4, 4, 7},
		'o': {7, 5, 5, 5, 7},
		'r': {6, 5, 6, 5, 5},
	}
	word := greeting()
	canvas := image.NewGray(image.Rect(0, 0, 4*len(word)-1, 5))
	for i, letter := range word {
		for y, row := range font[letter] {
			for x := range 3 {
				if row & (4 >> x) != 0 {
					canvas.SetGray(4*i+x, y, color.Gray{Y: 255})
				}
			}
		}
	}
	if err := png.Encode(os.Stdout, canvas); err != nil {
		panic(err)
	}
}
`

const bannerTest = `package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGreeting(t *testing.T) {
	if dir := os.Getenv("ORRERY_ARTIFACTS"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "banner.png"))
		if err != nil {
			t.Fatal(err)
		}
		args, stdout := os.Args, os.Stdout
		defer func() { os.Args, os.Stdout = args, stdout }()
		os.Args, os.Stdout = []string{"greeting", "--banner"}, f
		main()
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if got := greeting(); got != "hello" {
		t.Errorf("greeting() = %q, want %q", got, "hello")
	}
}
`
