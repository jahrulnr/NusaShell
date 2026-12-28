// The decorative avatar of a thread row. It is presentation only: the room's
// label is the stable handle the allocator hands out (roomlabel.go), and the
// animal that handle names picks a Coolicons glyph (components/avatar-icons.js,
// MIT — path data copied in, nothing fetched). Close relatives share the
// nearest animal icon the set has, so no species needs a picture of its own.
//
// Each GROUPS entry is [icon, names]: the Coolicons icon the group renders,
// then every animal name that belongs to it. The first name is the group's
// canonical animal; where Coolicons has no icon of that name the entry holds
// the closest animal icon in the set instead.
export const GROUPS = [
  ['cat', 'cat cougar lynx bobcat'],
  ['cat', 'leopard cheetah jaguar panther'],
  ['cat', 'tiger'],
  ['cat', 'lion'],
  ['dog', 'dog'],
  ['wolf', 'wolf coyote jackal hyena'],
  ['fox', 'fox'],
  ['bear', 'bear wombat'],
  ['bear', 'panda'],
  ['bear', 'koala'],
  ['eagle', 'eagle hawk falcon vulture condor'],
  ['owl', 'owl'],
  ['bird', 'raven crow jay magpie sparrow robin wren finch emu kiwi ostrich gull dove bird'],
  ['parrot', 'parrot macaw toucan'],
  ['bird', 'peacock'],
  ['duck', 'duck goose loon pelican platypus'],
  ['bird', 'swan'],
  ['bird', 'flamingo heron crane stork egret ibis'],
  ['penguin', 'penguin puffin'],
  ['turtle', 'frog toad'],
  ['turtle', 'salamander newt gecko iguana lizard'],
  ['turtle', 'python cobra viper'],
  ['turtle', 'turtle'],
  ['fish', 'dolphin orca'],
  ['fish', 'whale'],
  ['fish', 'shark'],
  ['fish', 'ray fish'],
  ['dog', 'seal'],
  ['fox', 'otter ferret weasel mink marten'],
  ['dog', 'badger'],
  ['raccoon', 'possum raccoon'],
  ['horse', 'llama alpaca'],
  ['horse', 'camel'],
  ['sheep', 'goat'],
  ['sheep', 'sheep'],
  ['horse', 'horse pony donkey mule'],
  ['cow', 'ox bison cow'],
  ['cow', 'buffalo yak'],
  ['pig', 'boar tapir aardvark pig'],
  ['horse', 'deer elk moose'],
  ['cow', 'elephant'],
  ['cow', 'rhino'],
  ['cow', 'hippo'],
  ['horse', 'giraffe'],
  ['horse', 'zebra'],
  ['bear', 'gorilla'],
  ['cat', 'baboon macaque lemur'],
  ['cat', 'chimp'],
  ['cat', 'sloth'],
  ['rabbit', 'kangaroo'],
  ['rabbit', 'mouse vole mole'],
  ['rabbit', 'rat shrew'],
  ['rabbit', 'hamster gerbil capybara chinchilla'],
  ['rabbit', 'squirrel chipmunk marmot'],
  ['rabbit', 'beaver'],
  ['rabbit', 'hare'],
  ['rabbit', 'rabbit'],
  ['bird', 'bat'],
  ['cat', 'hedgehog porcupine echidna armadillo'],
  ['cat', 'anteater'],
  ['bug', 'scorpion'],
  ['bug', 'crab'],
  ['bug', 'lobster'],
  ['bug', 'shrimp'],
  ['snail', 'squid'],
  ['snail', 'octopus'],
  ['snail', 'clam snail'],
  ['bug', 'cricket mantis'],
  ['bee', 'hornet wasp bee'],
  ['bug', 'beetle bug'],
  ['butterfly', 'dragonfly butterfly'],
  ['bug', 'firefly'],
];

const ANIMAL = new Map(GROUPS.flatMap(([icon, names]) => names.split(' ').map((name) => [name, icon])));

// A role label names what NusaShell opened the room for rather than an
// animal: an automation run, a channel chat, a skill pass. Its title still
// names the thing itself, so the avatar reads the title's own part instead
// of a column of "A"s and "W"s.
const ROLE_LABEL = /^(?:automation|whatsapp|telegram|skill)(?:-|$)/;

// roleTitlePart is the title's part after the role prefix: after
// "Skill review — ", else after the first " · " ("WhatsApp · Budi" → "Budi").
// Empty when the title carries neither.
function roleTitlePart(title) {
  const text = String(title || '').trim();
  const review = /^Skill review — (.*)$/.exec(text);
  if (review) return review[1].trim();
  const at = text.indexOf(' · ');
  return at >= 0 ? text.slice(at + 3).trim() : '';
}

// roomAvatar answers what a room row shows: { kind: 'icon', name } for the
// Coolicons glyph the label's animal names, { kind: 'letter', text } for the
// letter fallbacks. A label the allocator gave names its animal, numbered or
// not ("cat-2" is a cat). Any other label gets the first letter of the title —
// a role label ("automation-daily", "whatsapp-budi") that of the title's part
// after its role prefix — the label's own letter when there is no title, and
// "?" when there is neither. The renderer decides how to draw each kind.
export function roomAvatar({ label, title } = {}) {
  const handle = String(label || '').trim().toLowerCase();
  const icon = ANIMAL.get(handle.replace(/-\d+$/, ''));
  if (icon) return { kind: 'icon', name: icon };
  const source = (ROLE_LABEL.test(handle) && roleTitlePart(title)) || String(title || '').trim() || handle;
  const [first = '?'] = source;
  return { kind: 'letter', text: first.toUpperCase() };
}
