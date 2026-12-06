package remote

import (
	"crypto/rand"
)

// wordList has 256 short, common words that sound unlike each other, one per byte value. The
// CA's fingerprint and a pairing's match words are shown in them, so that the owner compares
// words between two screens rather than hex.
var wordList = [256]string{
	"acorn", "adobe", "agent", "album", "alley", "amber", "anchor", "angle",
	"apple", "apron", "arrow", "atlas", "attic", "audio", "autumn", "avenue",
	"badge", "bagel", "baker", "bamboo", "banjo", "barley", "basket", "beacon",
	"beaver", "bell", "berry", "bicycle", "birch", "biscuit", "blanket", "blossom",
	"bonfire", "border", "bottle", "bramble", "bread", "breeze", "brick", "bridge",
	"bronze", "brook", "bucket", "buffalo", "butter", "button", "cabin", "cactus",
	"camel", "candle", "canoe", "canyon", "carpet", "carrot", "castle", "cedar",
	"cello", "chalk", "cherry", "chess", "cider", "circle", "cliff", "clock",
	"cloud", "clover", "cobalt", "cocoa", "comet", "copper", "coral", "cotton",
	"cradle", "crane", "crayon", "cricket", "crystal", "cupboard", "dahlia", "daisy",
	"desert", "diamond", "dolphin", "domino", "donkey", "dragon", "drum", "eagle",
	"easel", "echo", "elbow", "elm", "ember", "engine", "fabric", "falcon",
	"feather", "fern", "fiddle", "fig", "flannel", "flute", "forest", "fossil",
	"fountain", "fox", "galaxy", "garden", "garlic", "gecko", "ginger", "glacier",
	"globe", "goose", "granite", "grape", "gravel", "guitar", "hammock", "harbor",
	"harvest", "hazel", "helmet", "heron", "hickory", "honey", "horizon", "husky",
	"igloo", "indigo", "iris", "island", "ivory", "jacket", "jasmine", "jelly",
	"jigsaw", "juniper", "kayak", "kettle", "kitten", "koala", "ladder", "lagoon",
	"lantern", "lemon", "lentil", "lilac", "linen", "lizard", "lobster", "locket",
	"lotus", "magnet", "mango", "maple", "marble", "meadow", "melon", "meteor",
	"mint", "mirror", "mitten", "monsoon", "mosaic", "moss", "muffin", "mustard",
	"napkin", "nectar", "needle", "nickel", "noodle", "nutmeg", "oak", "oasis",
	"ocean", "olive", "onion", "opal", "orbit", "orchid", "otter", "owl",
	"paddle", "palace", "panda", "paper", "parrot", "peach", "pebble", "pelican",
	"pepper", "piano", "pickle", "pigeon", "pillow", "pine", "planet", "plum",
	"pocket", "pony", "poppy", "pretzel", "puffin", "pumpkin", "quartz", "quilt",
	"rabbit", "radish", "raven", "reef", "ribbon", "river", "robin", "rocket",
	"saddle", "saffron", "salmon", "satin", "scarf", "seashell", "shadow", "sierra",
	"silver", "sketch", "sparrow", "spider", "spruce", "squirrel", "stamp", "starfish",
	"summit", "sunset", "swan", "tablet", "tango", "teapot", "thimble", "thunder",
	"tiger", "timber", "tomato", "topaz", "tulip", "tundra", "turtle", "umbrella",
	"valley", "velvet", "violet", "volcano", "walnut", "walrus", "willow", "zebra",
}

// FingerprintWords spells bytes as words, one per byte.
func FingerprintWords(b []byte) []string {
	out := make([]string, len(b))
	for i, v := range b {
		out[i] = wordList[v]
	}
	return out
}

// randomWords returns n words picked at random, for a pairing's match words.
func randomWords(n int) []string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return FingerprintWords(b)
}
