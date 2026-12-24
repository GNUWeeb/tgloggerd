// SPDX-License-Identifier: GPL-2.0-or-later
// @vitest-environment happy-dom
// The chat's photo viewer past what the chat has loaded: it opens at
// once, then asks for the photos and videos around the item
// (only=media), and for those before and after once the item is near
// an end, one request at a time each way; after an album it goes on
// from the album's last item; a run of windows with nothing to show
// (deleted, while the chat hides them) goes on until the chat ends; a
// forum topic is kept.
import { beforeEach, describe, expect, it } from 'vitest';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { callsTo, fakeApi, fixture, json, renderPage, setup, type Call } from '../test/page.tsx';
import { FORUM_GROUP, TOPICS } from '../../standin/kinds.ts';
import { AHEAD, MEDIA_WINDOW } from './chat-viewer.tsx';
import type { ChatProps } from './chat.tsx';
import type { GroupsProps } from './groups.tsx';
import type { ChatMedia, ChatMessage } from '../types.ts';

beforeEach(setup);

const gid = () => fixture<GroupsProps>('/groups').props.rows[0]!.id;

function maker(url: string) {
	const t = fixture<ChatProps>(url).props.messages.find((m) => m.content_type === 'text' && !m.sender_chat)!;
	const pic = (id: number, o: Partial<ChatMedia> = {}): ChatMedia => ({ stored: true, url: `/files/p${id}`, thumb: `/files/p${id}`, render: 'image', w: 4, h: 3, ...o });
	return (id: number, o: Partial<ChatMessage> = {}): ChatMessage => ({
		...t, id: 1e9 + id, message_id: id, content_type: 'photo', text: '', entities: [], media: pic(id), album: [], reply_to: null, forward: null, forward_from: undefined,
		edits: [], edited_at: null, deleted_at: null, link_preview: null, detail: null, reactions: [], ...o,
	});
}

// Go's only=media window over these messages, oldest first: before and
// around by message id, after by an album's last item.
function media(all: ChatMessage[], hold?: (c: Call) => Promise<void> | void) {
	const last = (m: ChatMessage) => m.album.at(-1)?.message_id ?? m.message_id;
	return async (c: Call) => {
		await hold?.(c);
		const q = c.query;
		const n = Number(q.get('limit'));
		let w: ChatMessage[];
		if (q.get('before')) w = all.filter((m) => m.message_id < Number(q.get('before'))).slice(-n);
		else if (q.get('after')) w = all.filter((m) => last(m) > Number(q.get('after'))).slice(0, n);
		else if (q.get('around')) {
			const a = Number(q.get('around'));
			const older = all.filter((m) => m.message_id <= a).slice(-(n - Math.floor(n / 2)));
			w = [...older, ...all.filter((m) => m.message_id > a).slice(0, n - older.length)];
		} else w = all.slice(-n);
		const lo = w[0]?.message_id ?? Number(q.get('before') ?? q.get('after') ?? q.get('around'));
		const hi = w.at(-1)?.message_id ?? lo;
		return { messages: w, has_older: all.some((m) => m.message_id < lo), has_newer: all.some((m) => m.message_id > hi) };
	};
}

function show(url: string, chatMsgs: ChatMessage[], handler: (c: Call) => unknown, o: { show_deleted?: boolean } = {}) {
	const p = fixture<ChatProps>(url).props;
	const v = fixture<ChatProps>(url).viewer;
	const calls = fakeApi('superadmin', {
		'GET /api/chats/group/:id/messages': (c) => (c.query.get('only') === 'media' ? handler(c) : { messages: [], has_older: false, has_newer: false }),
	});
	renderPage(url, 'superadmin', { props: { ...p, messages: chatMsgs, at: null, has_older: true, has_newer: false }, viewer: { ...v, chat: { ...v.chat!, ...o } } });
	pages = () => callsTo(calls, 'GET', /^\/api\/page\//);
	return () => callsTo(calls, 'GET', /^\/api\/chats\/group\/-?\d+\/messages$/).filter((c) => c.query.get('only') === 'media');
}
let pages: () => Call[] = () => [];

const viewer = () => screen.queryByRole('dialog', { name: 'Photos and videos' });
const stageSrc = () => viewer()!.querySelector('.a-carousel-stage img')?.getAttribute('src');
const thumbs = () => [...within(viewer()!).getByRole('group', { name: 'Photos and videos of the chat' }).querySelectorAll('button')];
const open = (id: number) => fireEvent.click(within(document.getElementById(`m${id}`)!).getAllByRole('link', { name: 'Photo' })[0]!);
const key = (k: string) => fireEvent.keyDown(window, { key: k });
const q = (c: Call) => Object.fromEntries([...c.query.entries()].filter(([k]) => k !== 'only'));
const step = (k: string, n: number) => { for (let j = 0; j < n; j++) key(k); };

// 100 photos, ids 1000 to 1990 by tens.
const ids = Array.from({ length: 100 }, (_, i) => 1000 + i * 10);

describe('the viewer\'s windows of the chat\'s photos', () => {
	it('opens at once, then loads around the item and past both ends of the chat\'s own', async () => {
		const url = `/groups/${gid()}/chat`;
		const ph = maker(url);
		const all = ids.map((id) => ph(id));
		// The chat holds three photos with text between.
		const chat = [ph(1500), ph(1505, { content_type: 'text', media: null, text: 'hello' }), ph(1510), ph(1520)];
		const calls = show(url, chat, media(all));
		open(1510);
		expect(stageSrc()).toBe('/files/p1510');
		expect(thumbs()).toHaveLength(3);
		await waitFor(() => expect(thumbs().length).toBe(MEDIA_WINDOW));
		expect(q(calls()[0]!)).toEqual({ limit: String(MEDIA_WINDOW), around: '1510' });
		expect(calls()[0]!.query.get('only')).toBe('media');
		expect(stageSrc()).toBe('/files/p1510');
		// No more until the item nears an end.
		expect(calls()).toHaveLength(1);
		const left = thumbs().findIndex((b) => b.getAttribute('aria-current') === 'true');
		step('ArrowLeft', left - AHEAD + 1);
		await waitFor(() => expect(calls()).toHaveLength(2));
		// Before the oldest held: the window around held 1370 to 1660.
		expect(q(calls()[1]!)).toEqual({ limit: String(MEDIA_WINDOW), before: '1370' });
		await waitFor(() => expect(thumbs().length).toBe(2 * MEDIA_WINDOW));
		// Stepping on older goes on past the first window held.
		step('ArrowLeft', 20);
		expect(stageSrc()).toBe('/files/p1210');
	});

	it('asks once each way at a time, however often the reader steps', async () => {
		const url = `/groups/${gid()}/chat`;
		const ph = maker(url);
		const all = ids.map((id) => ph(id));
		let release!: () => void;
		const gate = new Promise<void>((r) => { release = r; });
		const calls = show(url, [ph(1500), ph(1510), ph(1520)], media(all, (c) => (c.query.get('before') ? gate : undefined)));
		const before = () => calls().filter((c) => c.query.get('before'));
		open(1510);
		await waitFor(() => expect(thumbs().length).toBe(MEDIA_WINDOW));
		step('ArrowLeft', 10);
		await waitFor(() => expect(before()).toHaveLength(1));
		// While it runs, more steps near the end ask nothing more.
		step('ArrowLeft', 3);
		step('ArrowRight', 1);
		step('ArrowLeft', 2);
		await act(async () => { await new Promise((r) => setTimeout(r, 50)); });
		expect(before()).toHaveLength(1);
		expect(stageSrc()).toBe('/files/p1370');
		await act(async () => release());
		await waitFor(() => expect(thumbs().length).toBe(2 * MEDIA_WINDOW));
		expect(stageSrc()).toBe('/files/p1370');
		// The next one once the item nears the new end.
		step('ArrowLeft', MEDIA_WINDOW - AHEAD + 1);
		await waitFor(() => expect(before()).toHaveLength(2));
		expect(before()[1]!.query.get('before')).toBe('1070');
		// Never newer: the item stayed far from the newest end.
		expect(calls().filter((c) => c.query.get('after'))).toHaveLength(0);
	});

	it('goes on after an album from its last item\'s id', async () => {
		const url = `/groups/${gid()}/chat`;
		const ph = maker(url);
		const pic = (id: number): ChatMedia => ({ stored: true, url: `/files/p${id}`, thumb: `/files/p${id}`, render: 'image', w: 4, h: 3, message_id: id, kind: 'photo' });
		const album = ph(1500, { media: pic(1500), album: [pic(1501), pic(1502)] });
		const all = ids.map((id) => (id === 1500 ? album : ph(id)));
		// The window around the item fails: the chat's own end, the
		// album, is where the newer ones go on from.
		const win = media(all);
		const calls = show(url, [ph(1480), ph(1490), album], (c) => (c.query.get('around') ? json(500, { error: 'server_error' }) : win(c)));
		open(1490);
		await waitFor(() => expect(calls().some((c) => c.query.get('after'))).toBe(true));
		expect(calls().find((c) => c.query.get('after'))!.query.get('after')).toBe('1502');
		await waitFor(() => expect(thumbs().length).toBe(5 + 2 * MEDIA_WINDOW));
		expect(stageSrc()).toBe('/files/p1490');
		key('ArrowRight');
		key('ArrowRight');
		key('ArrowRight');
		key('ArrowRight');
		expect(stageSrc()).toBe('/files/p1510');
	});

	it('follows a run of windows with nothing to show to the chat\'s start, while the chat hides deleted ones', async () => {
		const url = `/groups/${gid()}/chat`;
		const ph = maker(url);
		const del = '2026-11-16T10:00:00Z';
		// 75 deleted photos, then three shown.
		const all = [...ids.slice(0, 75).map((id) => ph(id, { deleted_at: del })), ph(1800), ph(1810), ph(1820)];
		const calls = show(url, [ph(1800), ph(1810), ph(1820)], media(all), { show_deleted: false });
		open(1800);
		await waitFor(() => expect(calls().filter((c) => c.query.get('before'))).toHaveLength(3));
		const before = calls().filter((c) => c.query.get('before')).map((c) => Number(c.query.get('before')));
		// Around 1800 held 14 deleted older ones; then 30, 30 and the last.
		expect(before).toEqual([1610, 1310, 1010]);
		await act(async () => { await new Promise((r) => setTimeout(r, 50)); });
		// The chat starts there: has_older false ends it.
		expect(calls().filter((c) => c.query.get('before'))).toHaveLength(3);
		expect(thumbs()).toHaveLength(3);
	});

	it('goes on past a run of photos with nothing to show, by their ids, never asking twice for the same', async () => {
		const url = `/groups/${gid()}/chat`;
		const ph = maker(url);
		// 40 photo rows without their media between shown ones.
		const all = [ph(900), ph(910), ...ids.slice(0, 40).map((id) => ph(id, { media: null })), ph(1800), ph(1810)];
		const calls = show(url, [ph(1800), ph(1810)], media(all));
		open(1800);
		const before = () => calls().filter((c) => c.query.get('before')).map((c) => Number(c.query.get('before')));
		// Around 1800 held 14 of them; before the oldest of those come
		// the rest and the two shown, where the chat starts.
		await waitFor(() => expect(thumbs()).toHaveLength(4));
		await act(async () => { await new Promise((r) => setTimeout(r, 50)); });
		expect(before()).toEqual([1260]);
		key('ArrowLeft');
		expect(stageSrc()).toBe('/files/p910');
		key('ArrowLeft');
		expect(stageSrc()).toBe('/files/p900');
	});

	it('asks again past an end whose window failed, at the next step there', async () => {
		const url = `/groups/${gid()}/chat`;
		const ph = maker(url);
		const all = ids.map((id) => ph(id));
		let fail = true;
		const win = media(all);
		const calls = show(url, [ph(1500), ph(1510)], (c) => (c.query.get('around') ? json(500, { error: 'server_error' }) : fail && c.query.get('before') ? json(500, { error: 'server_error' }) : win(c)));
		const before = () => calls().filter((c) => c.query.get('before'));
		open(1500);
		await waitFor(() => expect(before()).toHaveLength(1));
		await act(async () => { await new Promise((r) => setTimeout(r, 50)); });
		expect(stageSrc()).toBe('/files/p1500');
		fail = false;
		// At the oldest held, Older is still a step: the chat may go on.
		const older = within(viewer()!).getByRole('button', { name: 'Older' }) as HTMLButtonElement;
		expect(older.disabled).toBe(false);
		fireEvent.click(older);
		await waitFor(() => expect(before()).toHaveLength(2));
		await waitFor(() => expect(thumbs().length).toBeGreaterThan(2 + MEDIA_WINDOW - 1));
		expect(stageSrc()).toBe('/files/p1500');
		key('ArrowLeft');
		expect(stageSrc()).toBe('/files/p1490');
	});

	it('keeps to the forum topic the chat shows', async () => {
		const t = TOPICS[1]!.id;
		const url = `/groups/${FORUM_GROUP.id}/chat?topic=${t}`;
		const ph = maker(url);
		const all = ids.map((id) => ph(id, { topic_id: t }));
		const calls = show(url, [ph(1000, { topic_id: t }), ph(1010, { topic_id: t })], media(all));
		open(1000);
		await waitFor(() => expect(thumbs().length).toBe(MEDIA_WINDOW));
		step('ArrowRight', MEDIA_WINDOW - AHEAD);
		await waitFor(() => expect(calls()).toHaveLength(2));
		expect(calls()[1]!.query.get('after')).toBe('1290');
		expect(calls().every((c) => c.query.get('topic') === String(t))).toBe(true);
		// "Show in chat" for a photo the chat has not loaded opens the
		// chat there, in the topic.
		expect(stageSrc()).toBe('/files/p1250');
		fireEvent.click(within(viewer()!).getByRole('link', { name: 'Show in chat' }));
		await waitFor(() => expect(viewer()).toBeNull());
		await waitFor(() => expect(pages().some((c) => c.query.get('at') === '1250')).toBe(true));
		expect(pages().find((c) => c.query.get('at') === '1250')!.query.get('topic')).toBe(String(t));
	});
});
