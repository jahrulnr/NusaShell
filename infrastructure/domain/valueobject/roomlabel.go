package valueobject

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// RoomLabel rules. A label is a short lowercase handle a person can type to
// name a room from a chat ("/room @fox"): 1–48 characters of a–z, 0–9 and
// inner hyphens. A room the owner opens gets an animal from the allocator;
// a room NusaShell opens by itself names its role instead (RoleLabel).

// RoomLabelMax is the most characters a room label may hold.
const RoomLabelMax = 48

// NormalizeLabel canonicalizes a typed label: trimmed, lowercased, without
// a leading "@".
func NormalizeLabel(raw string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
}

// ValidLabel reports whether a normalized label is a usable handle.
func ValidLabel(label string) bool {
	if len(label) < 1 || len(label) > RoomLabelMax || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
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

// RoleLabel names a room NusaShell opens by itself — an automation run, a
// channel chat, a skill pass — instead of the animal pool the owner's own
// threads draw from. The parts say what opened the room and what it is
// about, in that order; each is slugged (lowercase, diacritics folded away
// by NFD, every run of characters outside a–z and 0–9 one hyphen, no hyphen
// at either end), empty parts drop out — a name with nothing usable left
// ("🤖", "日本語") leaves the role alone — and the rest is joined with
// hyphens and cut to RoomLabelMax, preferring a hyphen boundary and never
// ending in one.
func RoleLabel(parts ...string) string {
	slugged := make([]string, 0, len(parts))
	for _, part := range parts {
		if s := slugLabel(part); s != "" {
			slugged = append(slugged, s)
		}
	}
	return cutLabel(strings.Join(slugged, "-"), RoomLabelMax)
}

// RoleLabelSuffix appends a trailing word that survives the cut — a
// sidekick's "sidekick" after its lead's label: <base>-<suffix>. When the
// joined label would pass RoomLabelMax the base is shortened to make room,
// so the suffix still reads. An empty base answers the suffix alone, and a
// suffix with nothing usable answers the base.
func RoleLabelSuffix(base, suffix string) string {
	base, suffix = slugLabel(base), slugLabel(suffix)
	if suffix == "" {
		return base
	}
	if base == "" {
		return suffix
	}
	return fitSuffix(base, suffix)
}

// UniqueLabel answers the label a room takes from base next to the labels
// in use: base itself when it is free, else base-2, base-3, … the smallest
// number free. Every answer stays within RoomLabelMax — the base is
// shortened to make room for the number the same way RoleLabelSuffix
// shortens it for a suffix — and nothing here is random.
func UniqueLabel(base string, used map[string]bool) string {
	base = cutLabel(base, RoomLabelMax)
	if base == "" {
		return ""
	}
	if !used[base] {
		return base
	}
	for n := 2; ; n++ {
		candidate := fitSuffix(base, itoa(n))
		if !used[candidate] {
			return candidate
		}
	}
}

// fitSuffix joins base and suffix with a hyphen, shortening base so the
// whole stays within RoomLabelMax. The suffix is kept whole unless it alone
// is longer than a label may be.
func fitSuffix(base, suffix string) string {
	room := RoomLabelMax - len(suffix) - 1
	if room <= 0 {
		return cutLabel(suffix, RoomLabelMax)
	}
	return cutLabel(base, room) + "-" + suffix
}

// cutLabel shortens a slug to at most limit bytes. It never splits a word
// when it can avoid it: a cut that would land mid-word moves back to the last
// hyphen inside the kept part — as long as that keeps at least half of the
// room, so a long single name is cut hard rather than losing the whole name
// to a short role prefix. The answer never ends in a hyphen.
func cutLabel(slug string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(slug) <= limit {
		return slug
	}
	kept := slug[:limit]
	if slug[limit] != '-' {
		if i := strings.LastIndexByte(kept, '-'); i >= limit/2 {
			kept = kept[:i]
		}
	}
	return strings.TrimRight(kept, "-")
}

// slugLabel folds one name into label characters: lowercased, diacritics
// dropped through NFD, every run of characters outside a–z and 0–9 one
// hyphen, no hyphen at either end.
func slugLabel(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if gap && b.Len() > 0 {
				b.WriteByte('-')
			}
			gap = false
			b.WriteRune(r)
			continue
		}
		gap = true
	}
	return b.String()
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

// AnimalLabel reports whether a label — its own "-N" number aside — is one
// of the animal names the allocator hands out. A room renamed by a
// collision keeps its family when it is an animal; a role label is
// numbered instead.
func AnimalLabel(label string) bool {
	base := labelNumberSuffix.ReplaceAllString(label, "")
	for _, fam := range animalFamilies {
		if slices.Contains(fam, base) {
			return true
		}
	}
	return false
}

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
