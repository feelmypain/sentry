import { activeMention, mentionSearch, mentionToken, selectedMentions } from "./chat-mentions.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("mention trigger detects @ without hijacking emails or spanning newlines", () => {
  assert.equal(activeMention("user@example.com", 16), null);
  assert.equal(activeMention("picked @[finding#1 X]", 21), null);
  assert.deepEqual(activeMention("see @finding then more", 12), { start: 4, end: 12, query: "finding" });
  assert.equal(activeMention("@finding\nnext line", 13), null);
});

test("categories, keyword search, IP and legacy Chinese aliases", () => {
  assert.equal(mentionSearch("").categories.length, 9);
  assert.equal(mentionSearch("find").categories[0].kind, "finding");
  assert.equal(mentionSearch("finding").kind, "finding");
  assert.equal(mentionSearch("finding SQLi").query, "SQLi");
  assert.equal(mentionSearch("ip 192.0.2.1").kind, "ip");
  assert.equal(mentionSearch("endpoint GET /api").query, "GET /api");
  assert.equal(mentionSearch("漏洞").kind, "finding");
  assert.equal(mentionSearch("acme.com").kind, "");
});

test("tokens embed the english kind and round-trip; removing one keeps its neighbors", () => {
  const first = mentionToken({ kind: "finding", id: 12, label: "Title[1]\nDesc" });
  const second = mentionToken({ kind: "ip", id: 13, label: "192.0.2.1" });
  assert.equal(first, "@[finding#12 Title（1） Desc]");
  const value = `analyze ${first} and ${second}`;
  const selected = selectedMentions(value);
  assert.equal(selected.length, 2);
  assert.equal(selected[0].label, "Finding #12 · Title（1） Desc");
  const next = value.slice(0, selected[0].start) + value.slice(selected[0].start + selected[0].token.length);
  assert.equal(selectedMentions(next)[0].token, second);
});

test("legacy Chinese-label tokens still parse and render", () => {
  const legacy = selectedMentions("old @[漏洞#7 旧标题]");
  assert.equal(legacy.length, 1);
  assert.equal(legacy[0].token, "@[漏洞#7 旧标题]");
  assert.equal(legacy[0].label, "Finding #7 · 旧标题");
});
