// The decorative avatar of a thread row. It is presentation only: the room's
// label is the stable handle the allocator hands out (roomlabel.go), and the
// glyph is the animal that handle names. Close relatives share the nearest animal
// Unicode has, so no species needs a picture of its own, and nothing is fetched.
const GROUPS = [
  ['🐱', 'cat cougar lynx bobcat'],
  ['🐆', 'leopard cheetah jaguar panther'],
  ['🐯', 'tiger'],
  ['🦁', 'lion'],
  ['🐶', 'dog'],
  ['🐺', 'wolf coyote jackal hyena'],
  ['🦊', 'fox'],
  ['🐻', 'bear wombat'],
  ['🐼', 'panda'],
  ['🐨', 'koala'],
  ['🦅', 'eagle hawk falcon vulture condor'],
  ['🦉', 'owl'],
  ['🐦', 'raven crow jay magpie sparrow robin wren finch emu kiwi ostrich gull dove'],
  ['🦜', 'parrot macaw toucan'],
  ['🦚', 'peacock'],
  ['🦆', 'duck goose loon pelican platypus'],
  ['🦢', 'swan'],
  ['🦩', 'flamingo heron crane stork egret ibis'],
  ['🐧', 'penguin puffin'],
  ['🐸', 'frog toad'],
  ['🦎', 'salamander newt gecko iguana lizard'],
  ['🐍', 'python cobra viper'],
  ['🐢', 'turtle'],
  ['🐬', 'dolphin orca'],
  ['🐋', 'whale'],
  ['🦈', 'shark'],
  ['🐟', 'ray'],
  ['🦭', 'seal'],
  ['🦦', 'otter ferret weasel mink marten'],
  ['🦡', 'badger'],
  ['🦝', 'possum'],
  ['🦙', 'llama alpaca'],
  ['🐫', 'camel'],
  ['🐐', 'goat'],
  ['🐑', 'sheep'],
  ['🐴', 'horse pony donkey mule'],
  ['🐂', 'ox bison'],
  ['🐃', 'buffalo yak'],
  ['🐗', 'boar tapir aardvark'],
  ['🦌', 'deer elk moose'],
  ['🐘', 'elephant'],
  ['🦏', 'rhino'],
  ['🦛', 'hippo'],
  ['🦒', 'giraffe'],
  ['🦓', 'zebra'],
  ['🦍', 'gorilla'],
  ['🐒', 'baboon macaque lemur'],
  ['🐵', 'chimp'],
  ['🦥', 'sloth'],
  ['🦘', 'kangaroo'],
  ['🐭', 'mouse vole mole'],
  ['🐀', 'rat shrew'],
  ['🐹', 'hamster gerbil capybara chinchilla'],
  ['🐿️', 'squirrel chipmunk marmot'],
  ['🦫', 'beaver'],
  ['🐇', 'hare'],
  ['🐰', 'rabbit'],
  ['🦇', 'bat'],
  ['🦔', 'hedgehog porcupine echidna armadillo'],
  ['🐜', 'anteater'],
  ['🦂', 'scorpion'],
  ['🦀', 'crab'],
  ['🦞', 'lobster'],
  ['🦐', 'shrimp'],
  ['🦑', 'squid'],
  ['🐙', 'octopus'],
  ['🦪', 'clam'],
  ['🦗', 'cricket mantis'],
  ['🐝', 'hornet wasp'],
  ['🐞', 'beetle'],
  ['🦋', 'dragonfly'],
  ['🐛', 'firefly'],
];

const ANIMAL = new Map(GROUPS.flatMap(([glyph, names]) => names.split(' ').map((name) => [name, glyph])));

// roomAvatar answers the glyph a room row shows. A label the allocator gave names
// its animal, numbered or not ("cat-2" is a cat). Any other label gets the first
// letter of the title, the label's own letter when there is no title, and "?"
// when there is neither.
export function roomAvatar({ label, title } = {}) {
  const handle = String(label || '').trim().toLowerCase();
  const animal = ANIMAL.get(handle.replace(/-\d+$/, ''));
  if (animal) return animal;
  const [first = '?'] = String(title || '').trim() || handle;
  return first.toUpperCase();
}
