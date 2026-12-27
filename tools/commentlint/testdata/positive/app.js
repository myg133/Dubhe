const url = "https://example.com//path";
const block = "/* not a comment */";
const tpl = `http://example.com/#frag ${1 + 2} /* not a comment */`;
const re = /https?:\/\/example\.com\/\//;
const ratio = 10 / 2 / 1;
const hash = '# not a comment';
console.log(url, block, tpl, re, ratio, hash);
