// Platform-neutral helpers shared by the Node and browser contract builds.
const encoder = new TextEncoder();
export const utf8Length = value => encoder.encode(value).byteLength;

export const customFormats = Object.freeze({
  "name-128-bytes": value => utf8Length(value) <= 128,
  "uint64-decimal": value =>
    /^(0|[1-9][0-9]{0,19})$/.test(value) &&
    (value.length < 20 || value <= "18446744073709551615")
});
