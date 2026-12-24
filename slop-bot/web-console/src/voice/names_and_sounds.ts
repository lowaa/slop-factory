// Slop Voice's own rules for names and pronunciations. It refuses all that
// comes with one that breaks them: the connection for a name, and every reply
// for a pronunciation. So neither is ever sent.
export const mostNames = 20;
export const longestName = 40;
export const mostPronunciations = 50;
const longestWord = 64;
const longestSound = 200;

const phonemes = "AIOQSTWYabcdefhijklmnopqrstuvwxyzæðŋœøɐɑɒɔɕəɚɛɜɟɡɣɥɨɪɯɰɲɳɴɸɹɻɽɾʁʂʃʈʊʋʌʎʒʔʝʤʦʧˈˌː\u0303θχᵊᵻβ ";
const respelling = /^[A-Za-z]+(?:['-][A-Za-z]+)*(?: [A-Za-z]+(?:['-][A-Za-z]+)*)*$/;
const name = /^[\p{L}\p{Nd} \-_.'’]+$/u;

const bytes = (text: string) => new TextEncoder().encode(text).length;

export function validName(text: string) {
  return name.test(text) && Array.from(text).length <= longestName && text.split(" ").length <= 4;
}

export function validWord(text: string) {
  return text !== "" && bytes(text) <= longestWord && !Array.from(text).some(character => character <= " ");
}

export function validSound(text: string) {
  return bytes(text) <= longestSound && (respelling.test(text) || phonetic(text));
}

function phonetic(text: string) {
  const [, sounds] = /^\/(.*)\/$/u.exec(text) ?? [];
  return !!sounds?.trim() && Array.from(sounds).every(sound => phonemes.includes(sound));
}

// namesIn reads names as typed, one to a line, and tells which can't be used.
export function namesIn(typed: string): { names: string[]; unusable: string[] } {
  // Composed, as an accent by itself is no letter.
  const all = [...new Set(typed.split("\n").map(line => line.trim().normalize("NFC")).filter(Boolean))];
  return { names: all.filter(validName).slice(0, mostNames), unusable: all.filter(one => !validName(one)) };
}
