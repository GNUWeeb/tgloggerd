// SPDX-License-Identifier: GPL-2.0-or-later
// The stand-in's window of a chat's photos and videos alone
// (?only=media), as Go answers it: only those messages, the cursors and
// has_older and has_newer counted among them, an album one message that
// goes on after its last item's id, and the topic kept.
import { describe, expect, it } from 'vitest';
import { chatFor, chatWindow } from './fixtures.ts';
import { groups } from '../../mockup/src/data/groups.js';
import { FORUM_GROUP, TOPICS, topicOf } from './kinds.ts';

type Item = { message_id?: number; deleted_at?: string; stored: boolean };
type Msg = { message_id: number; content_type: string; topic_id: number | null; media: Item | null; album: Item[]; deleted_at: string | null };
type Win = { messages: Msg[]; has_older: boolean; has_newer: boolean };

const chat = () => chatFor('group', String(groups[0]!.id), 'superadmin');
const win = (a: Record<string, number | boolean>, limit = 30, c = chat()) => chatWindow(c, { media: true, ...a }, limit, true) as Win;
const lastId = (m: Msg) => m.album.at(-1)?.message_id ?? m.message_id;

// Every media message of the chat, walked newest to oldest.
function walk(c = chat(), topic?: number): Msg[] {
	const out: Msg[] = [];
	let w = win(topic === undefined ? {} : { topic }, 30, c);
	out.unshift(...w.messages);
	while (w.has_older) {
		w = win({ before: out[0]!.message_id, ...(topic === undefined ? {} : { topic }) }, 30, c);
		out.unshift(...w.messages);
	}
	return out;
}

describe('stand-in chat media window', () => {
	it('holds only photos and videos, more than one window of them, of every sort', () => {
		const all = walk();
		expect(all.every((m) => m.content_type === 'photo' || m.content_type === 'video')).toBe(true);
		expect(all.length).toBeGreaterThan(30);
		const ids = all.map((m) => m.message_id);
		expect([...ids].sort((a, b) => a - b)).toEqual(ids);
		expect(new Set(ids).size).toBe(ids.length);
		// Albums, deletions and unstored files for the viewer to show.
		expect(all.some((m) => m.album.length > 0)).toBe(true);
		expect(all.some((m) => m.deleted_at)).toBe(true);
		expect(all.some((m) => m.album.some((a) => a.deleted_at))).toBe(true);
		expect(all.some((m) => !m.media!.stored)).toBe(true);
		expect(win({ before: all[0]!.message_id }).messages).toEqual([]);
	});

	it('goes on after an album from its last item, and gives the album again after its own id', () => {
		const all = walk();
		const i = all.findIndex((m) => m.album.length > 0);
		const album = all[i]!;
		const next = win({ after: lastId(album) }, 5);
		expect(next.messages[0]!.message_id).toBe(all[i + 1]!.message_id);
		expect(next.has_older).toBe(true);
		expect(win({ after: album.message_id }, 5).messages[0]!.message_id).toBe(album.message_id);
	});

	it('opens around a message: the older half with it, then the newer ones', () => {
		const all = walk();
		const at = all[20]!;
		const w = win({ at: at.message_id }, 10);
		expect(w.messages.map((m) => m.message_id)).toEqual(all.slice(16, 26).map((m) => m.message_id));
		expect(w.has_older && w.has_newer).toBe(true);
		// Around a message that is not a photo: where it would be.
		expect(win({ at: at.message_id + 1 }, 10).messages[4]!.message_id).toBe(at.message_id);
		// Around an album item: at its album.
		const album = all.find((m) => m.album.length > 0)!;
		expect(win({ at: lastId(album) }, 1).messages[0]!.message_id).toBe(album.message_id);
	});

	it('ends with has_newer false at the newest, and keeps to a topic', () => {
		const newest = win({});
		expect(newest.has_newer).toBe(false);
		expect(newest.has_older).toBe(true);
		const forum = chatFor('group', String(FORUM_GROUP.id), 'superadmin');
		const t = TOPICS[1]!.id;
		const inTopic = walk(forum, t);
		expect(inTopic.length).toBeGreaterThan(0);
		expect(inTopic.every((m) => m.topic_id === t)).toBe(true);
		expect(inTopic.length).toBeLessThan(walk(forum).length);
		expect(inTopic.every((m) => topicOf({ chat: FORUM_GROUP, message_id: m.message_id }) === t)).toBe(true);
	});
});
