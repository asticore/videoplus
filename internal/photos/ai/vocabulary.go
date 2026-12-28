package ai

import (
	"errors"
	"regexp"
	"strings"
)

// vocabulary splits text into the pieces that CLIP was trained with.
type vocabulary struct {
	ids   map[string]int64
	ranks map[[2]string]int
	bytes [256]string
	start int64
	end   int64
}

var pieces = regexp.MustCompile(`'s|'t|'re|'ve|'m|'ll|'d|\p{L}+|\p{N}|[^\s\p{L}\p{N}]+`)

func openVocabulary(file string) (*vocabulary, error) {
	lines, err := readLines(file)
	if err != nil {
		return nil, err
	}
	const size = 49152 - 256 - 2 // merges in use
	if len(lines) < size+1 {
		return nil, errors.New("the list of word pieces is not complete")
	}
	lines = lines[1 : size+1]
	v := &vocabulary{ids: map[string]int64{}, ranks: map[[2]string]int{}}
	// Each byte has a visible letter. Bytes that are not visible come last.
	var order []string
	add := func(from, to int) {
		for b := from; b <= to; b++ {
			v.bytes[b] = string(rune(b))
			order = append(order, v.bytes[b])
		}
	}
	add('!', '~')
	add('¡', '¬')
	add('®', 'ÿ')
	next := rune(256)
	for b := range 256 {
		if v.bytes[b] == "" {
			v.bytes[b] = string(next)
			order = append(order, v.bytes[b])
			next++
		}
	}
	for _, s := range order {
		v.ids[s] = int64(len(v.ids))
	}
	for _, s := range order {
		v.ids[s+"</w>"] = int64(len(v.ids))
	}
	for i, l := range lines {
		a, b, ok := strings.Cut(l, " ")
		if !ok {
			return nil, errors.New("the list of word pieces is damaged")
		}
		v.ranks[[2]string{a, b}] = i
		v.ids[a+b] = int64(512 + i)
	}
	v.start, v.end = 512+size, 512+size+1
	return v, nil
}

func (v *vocabulary) encode(text string) []int64 {
	const longest = 77
	out := []int64{v.start}
	for _, word := range pieces.FindAllString(strings.ToLower(text), -1) {
		var parts []string
		for i := range len(word) {
			parts = append(parts, v.bytes[word[i]])
		}
		parts[len(parts)-1] += "</w>"
		for len(parts) > 1 { // join the most common pair first
			best, rank := -1, len(v.ranks)
			for i := range len(parts) - 1 {
				if r, ok := v.ranks[[2]string{parts[i], parts[i+1]}]; ok && r < rank {
					best, rank = i, r
				}
			}
			if best < 0 {
				break
			}
			parts[best] += parts[best+1]
			parts = append(parts[:best+1], parts[best+2:]...)
		}
		for _, p := range parts {
			out = append(out, v.ids[p])
		}
	}
	return append(out[:min(len(out), longest-1)], v.end)
}

// labels are the things that photos are sorted by. The model picks the ones
// that fit best, so close neighbours belong in the list too.
var labels = strings.Split(strings.TrimSpace(`a beach
the sea
a lake
a river
a waterfall
mountains
a forest
a field
a garden
flowers
a tree
a desert
snow
a sunset
the night sky
fireworks
clouds
a rainbow
a city street
a skyline
a building
a church
a castle
a bridge
a house
a kitchen
a living room
a bedroom
a bathroom
an office
a classroom
a museum
a restaurant
a bar
a shop
a market
a playground
a swimming pool
a gym
a stadium
a concert
a wedding
a birthday party
a birthday cake
Christmas
Halloween
a graduation
a dance
a baby
a child
a selfie
a group of people
a crowd
a portrait
a dog
a cat
a bird
a horse
a cow
a sheep
a fish
an insect
a butterfly
a rabbit
a wild animal
a zoo
an aquarium
a farm
food
a pizza
a salad
a dessert
fruit
a barbecue
coffee
a drink
wine
a car
a motorcycle
a bicycle
a bus
a train
an airplane
an airport
a boat
a ship
a harbor
a road
camping
hiking
skiing
cycling
running
football
basketball
tennis
golf
surfing
swimming
climbing
fishing
a computer
a phone
a television
a book
a document
a receipt
a screenshot
a menu
a sign
a map
a whiteboard
a drawing
a painting
a sculpture
a toy
a board game
a musical instrument
clothes
shoes
jewelry
furniture
a tool
a plant
nothing but a blurry surface`), "\n")
