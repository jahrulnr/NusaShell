package valueobject

import (
	"regexp"
	"strings"
)

// RoomLabel rules. A label is a short lowercase handle a person can type to
// name a room from a chat ("/room @fox"): 1–24 characters of a–z, 0–9 and
// inner hyphens.

// NormalizeLabel canonicalizes a typed label: trimmed, lowercased, without
// a leading "@".
func NormalizeLabel(raw string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
}

// ValidLabel reports whether a normalized label is a usable handle.
func ValidLabel(label string) bool {
	if len(label) < 1 || len(label) > 24 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// animalFamilies are the names a new room's label is picked from, grouped so
// one family is one avatar glyph — the same grouping the web avatar maps to a
// picture (web/lib/thread-avatar.js GROUPS; a drift guard test keeps the two
// lists equal). Names inside a family are close relatives a single glyph
// covers.
var animalFamilies = [][]string{
	{"cat", "cougar", "lynx", "bobcat"},
	{"leopard", "cheetah", "jaguar", "panther"},
	{"tiger"},
	{"lion"},
	{"dog"},
	{"wolf", "coyote", "jackal", "hyena"},
	{"fox"},
	{"bear", "wombat"},
	{"panda"},
	{"koala"},
	{"eagle", "hawk", "falcon", "vulture", "condor"},
	{"owl"},
	{"raven", "crow", "jay", "magpie", "sparrow", "robin", "wren", "finch", "emu", "kiwi", "ostrich", "gull", "dove"},
	{"parrot", "macaw", "toucan"},
	{"peacock"},
	{"duck", "goose", "loon", "pelican", "platypus"},
	{"swan"},
	{"flamingo", "heron", "crane", "stork", "egret", "ibis"},
	{"penguin", "puffin"},
	{"frog", "toad"},
	{"salamander", "newt", "gecko", "iguana", "lizard"},
	{"python", "cobra", "viper"},
	{"turtle"},
	{"dolphin", "orca"},
	{"whale"},
	{"shark"},
	{"ray"},
	{"seal"},
	{"otter", "ferret", "weasel", "mink", "marten"},
	{"badger"},
	{"possum"},
	{"llama", "alpaca"},
	{"camel"},
	{"goat"},
	{"sheep"},
	{"horse", "pony", "donkey", "mule"},
	{"ox", "bison"},
	{"buffalo", "yak"},
	{"boar", "tapir", "aardvark"},
	{"deer", "elk", "moose"},
	{"elephant"},
	{"rhino"},
	{"hippo"},
	{"giraffe"},
	{"zebra"},
	{"gorilla"},
	{"baboon", "macaque", "lemur"},
	{"chimp"},
	{"sloth"},
	{"kangaroo"},
	{"mouse", "vole", "mole"},
	{"rat", "shrew"},
	{"hamster", "gerbil", "capybara", "chinchilla"},
	{"squirrel", "chipmunk", "marmot"},
	{"beaver"},
	{"hare"},
	{"rabbit"},
	{"bat"},
	{"hedgehog", "porcupine", "echidna", "armadillo"},
	{"anteater"},
	{"scorpion"},
	{"crab"},
	{"lobster"},
	{"shrimp"},
	{"squid"},
	{"octopus"},
	{"clam"},
	{"cricket", "mantis"},
	{"hornet", "wasp"},
	{"beetle"},
	{"dragonfly"},
	{"firefly"}}

var labelNumberSuffix = regexp.MustCompile(`-\d+$`)

// PickLabel chooses a new room's handle at random, preferring a family no
// live room uses, so the sidebar's glyphs stay distinct while any are free:
// first a free unnumbered name in an unused family, then any free unnumbered
// name, then — once every animal is taken — numbered names ("cat-2") for the
// smallest number with a free candidate. intn supplies the randomness and
// returns a uniform index in [0, n); used holds normalized labels, and a used
// numbered label counts its whole family as used.
func PickLabel(used map[string]bool, intn func(n int) int) string {
	familyUsed := make([]bool, len(animalFamilies))
	for label := range used {
		base := labelNumberSuffix.ReplaceAllString(label, "")
		for fi, fam := range animalFamilies {
			for _, name := range fam {
				if base == name {
					familyUsed[fi] = true
				}
			}
		}
	}
	freeUnusedFamily := []string{}
	freeAny := []string{}
	for fi, fam := range animalFamilies {
		for _, name := range fam {
			if used[name] {
				continue
			}
			freeAny = append(freeAny, name)
			if !familyUsed[fi] {
				freeUnusedFamily = append(freeUnusedFamily, name)
			}
		}
	}
	if len(freeUnusedFamily) > 0 {
		return freeUnusedFamily[intn(len(freeUnusedFamily))]
	}
	if len(freeAny) > 0 {
		return freeAny[intn(len(freeAny))]
	}
	for n := 2; ; n++ {
		numbered := []string{}
		for _, fam := range animalFamilies {
			for _, name := range fam {
				l := name + "-" + itoa(n)
				if !used[l] {
					numbered = append(numbered, l)
				}
			}
		}
		if len(numbered) > 0 {
			return numbered[intn(len(numbered))]
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
