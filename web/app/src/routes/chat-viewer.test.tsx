// SPDX-License-Identifier: GPL-2.0-or-later
// @vitest-environment happy-dom
// The chat's photo and video viewer: a message's own photo or video
// opens it at once from the chat's messages, albums flattened; the
// arrows, keys and strip step older (left) and newer (right); below the
// media its sender, date, caption and "Show in chat". Nothing is fetched
// from Telegram without a click, only the video opened at plays by
// itself, media loaded on click keep the strip to blurred previews, and
// Back closes it. A link preview's photo keeps the lightbox.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { callsTo, fakeApi, fixture, renderPage, setup } from '../test/page.tsx';
import { resetFetches } from '../ui/fetchfile.tsx';
import { SETTLE_MS } from './chat-viewer.tsx';
import type { ChatProps } from './chat.tsx';
import type { GroupsProps } from './groups.tsx';
import type { ChatMedia, ChatMessage } from '../types.ts';

beforeEach(() => { setup(); resetFetches(); });
afterEach(() => { vi.useRealTimers(); });

const gid = () => fixture<GroupsProps>('/groups').props.rows[0]!.id;
const chatUrl = () => `/groups/${gid()}/chat`;
const MINI = 'data:image/jpeg;base64,AAAA';

// Sample messages over the stand-in's first text message: its sender.
function sample() {
	const t = fixture<ChatProps>(chatUrl()).props.messages.find((m) => m.content_type === 'text' && m.sender && !m.sender_chat)!;
	const msg = (id: number, o: Partial<ChatMessage>): ChatMessage => ({
		...t, id: 1e9 + id, message_id: id, text: '', entities: [], album: [], reply_to: null, forward: null, forward_from: undefined,
		edits: [], edited_at: null, deleted_at: null, link_preview: null, detail: null, reactions: [], ...o,
	});
	const pic = (id: number, o: Partial<ChatMedia> = {}): ChatMedia => ({ stored: true, url: `/files/p${id}`, thumb: `/files/p${id}`, render: 'image', w: 4, h: 3, minithumb: MINI, ...o });
	const vid = (id: number, o: Partial<ChatMedia> = {}): ChatMedia => ({ stored: true, url: `/files/v${id}`, thumb: `/files/c${id}`, poster: `/files/c${id}`, minithumb: MINI, render: 'video', w: 16, h: 9, duration: 30, ...o });
	const photo = (id: number, o: Partial<ChatMessage> = {}, m: Partial<ChatMedia> = {}) => msg(id, { content_type: 'photo', media: pic(id, m), ...o });
	const video = (id: number, o: Partial<ChatMessage> = {}, m: Partial<ChatMedia> = {}) => msg(id, { content_type: 'video', media: vid(id, m), ...o });
	return { t, msg, pic, vid, photo, video };
}

type Show = { chat?: { media?: 'click' | 'auto'; show_deleted?: boolean }; api?: Parameters<typeof fakeApi>[1] };
function show(messages: ChatMessage[], o: Show = {}) {
	const url = chatUrl();
	const p = fixture<ChatProps>(url).props;
	const v = fixture<ChatProps>(url).viewer;
	const calls = fakeApi('superadmin', { 'GET /api/chats/group/:id/messages': () => ({ messages: [], has_older: false, has_newer: false }), ...o.api });
	renderPage(url, 'superadmin', { props: { ...p, messages, at: null, has_older: false, has_newer: false }, viewer: { ...v, chat: { ...v.chat!, ...o.chat } } });
	return calls;
}

const viewer = () => screen.queryByRole('dialog', { name: 'Photos and videos' });
const stage = () => viewer()!.querySelector('.a-carousel-stage') as HTMLElement;
const strip = () => within(viewer()!).getByRole('group', { name: 'Photos and videos of the chat' });
const current = () => strip().querySelector('[aria-current="true"]') as HTMLButtonElement;
const thumbs = () => [...strip().querySelectorAll('button')];
const openAt = (id: number, name = 'Photo', n = 0) => fireEvent.click(within(document.getElementById(`m${id}`)!).getAllByRole('link', { name })[n]!);
const key = (k: string) => fireEvent.keyDown(window, { key: k });
const srcs = (el: Element) => [...el.querySelectorAll('img')].map((i) => i.getAttribute('src'));
// A press from one point to another as a browser sends it: pointer and
// mouse events, then the click.
function press(el: Element, from: [number, number], to: [number, number] = from) {
	const at = (x: number, y: number) => ({ pointerId: 1, isPrimary: true, clientX: x, clientY: y, button: 0 });
	fireEvent.pointerDown(el, at(...from));
	fireEvent.mouseDown(el, at(...from));
	fireEvent.pointerMove(el, at((from[0] + to[0]) / 2, (from[1] + to[1]) / 2));
	fireEvent.pointerMove(el, at(...to));
	fireEvent.pointerUp(el, at(...to));
	fireEvent.mouseUp(el, at(...to));
	fireEvent.click(el, at(...to));
}

describe('the chat\'s photo viewer', () => {
	it('opens at once at the clicked photo, albums flattened, and steps older to the left and newer to the right', async () => {
		const s = sample();
		const album = s.photo(20, { text: 'Our trip', album: [s.pic(21, { message_id: 21, kind: 'photo' }), s.vid(22, { message_id: 22, kind: 'video' })] }, { message_id: 20, kind: 'photo' });
		show([s.photo(10), s.msg(15, { content_type: 'text', text: 'between', media: null }), album, s.photo(30)]);
		openAt(20, 'Photo', 1);
		// The album's second photo, from the chat's own messages.
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/p21');
		expect(thumbs()).toHaveLength(5);
		expect(thumbs().indexOf(current())).toBe(2);
		// Its message's caption on every item.
		expect(within(viewer()!).getByText('Our trip')).toBeTruthy();
		key('ArrowLeft');
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/p20');
		expect(within(viewer()!).getByText('Our trip')).toBeTruthy();
		fireEvent.click(within(viewer()!).getByRole('button', { name: 'Older' }));
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/p10');
		expect(within(viewer()!).queryByText('Our trip')).toBeNull();
		// The oldest, once the chat's photos around are known to start there.
		await waitFor(() => expect((within(viewer()!).getByRole('button', { name: 'Older' }) as HTMLButtonElement).disabled).toBe(true));
		fireEvent.click(thumbs()[4]!);
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/p30');
		await waitFor(() => expect((within(viewer()!).getByRole('button', { name: 'Newer' }) as HTMLButtonElement).disabled).toBe(true));
		key('ArrowLeft');
		// The album's video, by its blurred preview and a play button.
		expect(within(stage()).getByRole('button', { name: 'Play the video' })).toBeTruthy();
	});

	it('steps by a swipe, as a phone does', () => {
		const s = sample();
		show([s.photo(10), s.photo(20), s.photo(30)]);
		openAt(20);
		fireEvent.pointerDown(stage(), { clientX: 300 });
		fireEvent.pointerUp(stage(), { clientX: 100 });
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/p30');
		fireEvent.pointerDown(stage(), { clientX: 100 });
		fireEvent.pointerUp(stage(), { clientX: 330 });
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/p20');
		// A short move is not a swipe.
		fireEvent.pointerDown(stage(), { clientX: 100 });
		fireEvent.pointerUp(stage(), { clientX: 120 });
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/p20');
	});

	it('names the sender and the date, links the file, and shows the message in the chat', async () => {
		const s = sample();
		show([s.photo(10), s.photo(20)]);
		openAt(20);
		const box = viewer()!;
		expect(within(box).getByRole('link', { name: s.t.sender!.name }).getAttribute('href')).toBe(`/users/${s.t.sender!.id}`);
		expect(within(box).getByRole('link', { name: 'Open the file' }).getAttribute('href')).toBe('/files/p20');
		const link = within(box).getByRole('link', { name: 'Show in chat' });
		expect(link.getAttribute('href')).toBe(`${chatUrl()}?at=20`);
		// Focus starts on the close button.
		expect(document.activeElement).toBe(within(box).getByRole('button', { name: 'Close' }));
		fireEvent.click(link);
		await waitFor(() => expect(viewer()).toBeNull());
	});

	it('closes with Esc, the close button and a click beside the media', () => {
		const s = sample();
		show([s.photo(10), s.photo(20)]);
		for (const how of ['esc', 'button', 'beside'] as const) {
			openAt(20);
			expect(viewer()).toBeTruthy();
			if (how === 'esc') key('Escape');
			else if (how === 'button') fireEvent.click(within(viewer()!).getByRole('button', { name: 'Close' }));
			else press(stage(), [20, 20]);
			expect(viewer()).toBeNull();
		}
	});

	it('stays open after a drag that starts beside the photo', () => {
		const s = sample();
		show([s.photo(10), s.photo(20)]);
		openAt(20);
		press(stage(), [20, 20], [20, 220]);
		expect(viewer()).toBeTruthy();
		press(viewer()!, [5, 5], [5, 205]);
		expect(viewer()).toBeTruthy();
		// A short slip is still a click.
		press(stage(), [20, 20], [23, 22]);
		expect(viewer()).toBeNull();
	});

	it('keeps deleted items out when the chat hides them, all but the one clicked', () => {
		const s = sample();
		const del = '2026-11-16T10:00:00Z';
		const album = s.photo(20, {}, { message_id: 20, kind: 'photo' });
		album.album = [s.pic(21, { message_id: 21, kind: 'photo', deleted_at: del }), s.pic(22, { message_id: 22, kind: 'photo' })];
		const msgs = [s.photo(10), album, s.photo(30)];
		show(msgs, { chat: { show_deleted: false } });
		openAt(20);
		expect(thumbs()).toHaveLength(4);
		key('Escape');
		openAt(20, 'Photo', 1);
		expect(thumbs()).toHaveLength(5);
		expect(within(viewer()!).getByText('deleted')).toBeTruthy();
	});
});

describe('no fetch from Telegram without a click (rules 1 to 3)', () => {
	it('loads an unstored small photo shown a moment, as the chat does, and nothing when stepped past', () => {
		const s = sample();
		// Small unstored files: their url streams from Telegram.
		show([s.photo(10, {}, { stored: false, url: '/files/tg10', thumb: '/files/tg10' }), s.photo(20), s.photo(30, {}, { stored: false, url: '/files/tg30', thumb: '/files/tg30' }), s.photo(40)]);
		openAt(20);
		vi.useFakeTimers();
		const all = () => srcs(viewer()!);
		expect(all()).not.toContain('/files/tg10');
		expect(all()).not.toContain('/files/tg30');
		// The strip shows their blurred previews, and only stored ones preload.
		expect(srcs(strip()).filter((x) => x === MINI)).toHaveLength(2);
		expect(srcs(viewer()!.querySelector('.c-mv-preload')!)).toEqual([]);
		// Raced past: nothing.
		key('ArrowRight');
		act(() => { vi.advanceTimersByTime(SETTLE_MS - 1); });
		key('ArrowRight');
		act(() => { vi.advanceTimersByTime(2 * SETTLE_MS); });
		expect(all()).not.toContain('/files/tg30');
		// Stayed on: it loads, with no button, over its blurred preview.
		key('ArrowLeft');
		act(() => { vi.advanceTimersByTime(SETTLE_MS - 1); });
		expect(all()).not.toContain('/files/tg30');
		expect(within(stage()).queryByRole('button', { name: /Load from Telegram/ })).toBeNull();
		act(() => { vi.advanceTimersByTime(1); });
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/tg30');
		// Stepped back to, it shows at once.
		key('ArrowLeft');
		key('ArrowRight');
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/tg30');
	});

	it('shows a spinner while the photo loads, and a note when it cannot', () => {
		const s = sample();
		show([s.photo(10), s.photo(20, {}, { stored: false, url: '/files/tg20', thumb: '/files/tg20' }), s.photo(30)]);
		openAt(20);
		expect(within(stage()).getByRole('status', { name: 'Loading the photo' })).toBeTruthy();
		fireEvent.error(stage().querySelector('img')!);
		expect(within(stage()).getByRole('img', { name: 'Photo not available' })).toBeTruthy();
		expect(stage().querySelector('img')).toBeNull();
		key('ArrowRight');
		fireEvent.load(stage().querySelector('img')!);
		expect(within(stage()).queryByRole('status')).toBeNull();
		expect(stage().querySelector('img')!.classList.contains('loading')).toBe(false);
	});

	it('with media loaded on click, an unstored photo stepped to waits for its button', () => {
		const s = sample();
		show([s.photo(10), s.photo(20), s.photo(30, {}, { stored: false, url: '/files/tg30', thumb: '/files/tg30' })], { chat: { media: 'click' } });
		fireEvent.click(within(document.getElementById('m20')!).getByRole('button', { name: 'Show' }));
		openAt(20);
		vi.useFakeTimers();
		key('ArrowRight');
		act(() => { vi.advanceTimersByTime(5 * SETTLE_MS); });
		expect(srcs(viewer()!)).not.toContain('/files/tg30');
		fireEvent.click(within(stage()).getByRole('button', { name: /Load from Telegram/ }));
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/tg30');
	});

	it('plays a big video fetched in the chat by its button, and links the file fetched', async () => {
		const s = sample();
		const FETCH = '/api/files/tok-big/fetch';
		show([s.photo(10), s.video(20, {}, { stored: false, fetchable: true, fetch: FETCH, url: null, thumb: null, poster: undefined, size: 300 * 2 ** 20 })], {
			api: { [`POST ${FETCH}`]: () => ({ state: 'partial', url: '/files/tok-big', size: 300 * 2 ** 20 }) },
		});
		fireEvent.click(within(document.getElementById('m20')!).getByRole('button', { name: 'Fetch from Telegram' }));
		await waitFor(() => expect(viewer()).toBeTruthy());
		const v = stage().querySelector('video')!;
		expect(v.getAttribute('src')).toBe('/files/tok-big');
		expect(v.autoplay).toBe(true);
		expect(within(viewer()!).getByRole('link', { name: 'Open the file' }).getAttribute('href')).toBe('/files/tok-big');
	});

	it('shows an unstored photo it opened at, which was the click', () => {
		const s = sample();
		show([s.photo(10), s.photo(20, {}, { stored: false, url: '/files/tg20', thumb: '/files/tg20' })]);
		openAt(20);
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/tg20');
	});

	it('preloads a stored neighbour\'s picture', () => {
		const s = sample();
		show([s.photo(10), s.photo(20), s.photo(30)]);
		openAt(20);
		expect(srcs(viewer()!.querySelector('.c-mv-preload')!)).toEqual(['/files/p10', '/files/p30']);
	});

	it('plays only the video it opened at; one stepped to waits for its play button', () => {
		const s = sample();
		show([s.video(10), s.video(20), s.photo(30)]);
		openAt(20, 'Video');
		const v = stage().querySelector('video')!;
		expect(v.getAttribute('src')).toBe('/files/v20');
		expect(v.autoplay).toBe(true);
		key('ArrowLeft');
		expect(stage().querySelector('video')).toBeNull();
		// No poster either (it may be a cover still on Telegram).
		expect(srcs(stage())).toEqual([]);
		key('ArrowRight');
		// Back at the one opened at: it no longer plays by itself.
		expect(stage().querySelector('video')).toBeNull();
		fireEvent.click(within(stage()).getByRole('button', { name: 'Play the video' }));
		expect(stage().querySelector('video')!.getAttribute('src')).toBe('/files/v20');
	});

	it('draws the strip from stored photos and blurred previews only, never a video\'s poster', () => {
		const s = sample();
		show([s.photo(10), s.video(20), s.photo(30, {}, { minithumb: undefined, stored: false, url: '/files/tg30' }), s.photo(40)]);
		openAt(10);
		expect(srcs(strip())).toEqual(['/files/p10', MINI, '/files/p40']);
	});

	it('with media loaded on click: the opened one shows, the strip has blurred previews only, and nothing is preloaded', () => {
		const s = sample();
		show([s.photo(10), s.photo(20), s.photo(30)], { chat: { media: 'click' } });
		fireEvent.click(within(document.getElementById('m20')!).getByRole('button', { name: 'Show' }));
		openAt(20);
		expect(stage().querySelector('img')!.getAttribute('src')).toBe('/files/p20');
		expect(srcs(strip())).toEqual([MINI, MINI, MINI]);
		expect(srcs(viewer()!.querySelector('.c-mv-preload')!)).toEqual([]);
	});
});

describe('Back and the viewer (rule 4)', () => {
	it('closes on Back, staying on the chat', async () => {
		const s = sample();
		const calls = show([s.photo(10), s.photo(20)]);
		const was = history.state;
		openAt(20);
		expect(history.state).not.toEqual(was);
		await act(async () => { history.back(); });
		await waitFor(() => expect(viewer()).toBeNull());
		expect(history.state).toEqual(was);
		expect(callsTo(calls, 'GET', /^\/api\/page/)).toEqual([]);
		expect(document.getElementById('m20')).toBeTruthy();
	});

	it('leaves no history entry behind when closed otherwise', async () => {
		const s = sample();
		show([s.photo(10), s.photo(20)]);
		const was = history.state;
		const n = history.length;
		openAt(20);
		key('Escape');
		await waitFor(() => expect(viewer()).toBeNull());
		expect(history.state).toEqual(was);
		// Opening again reuses the entry closed, not one more.
		openAt(20);
		expect(history.length).toBe(n + 1);
		key('Escape');
		await waitFor(() => expect(history.state).toEqual(was));
	});
});

describe('what opens the viewer', () => {
	it('is only a message\'s own photo or video: a link preview\'s album and video keep the lightbox', () => {
		const s = sample();
		const album = { type: 'album', site: 'Telegram', title: 'Photos', desc: '', url: 'https://t.me/example/1', album: { caption: '', items: [s.pic(91, { url: '/files/lp1', thumb: '/files/lp1' }), s.pic(92)] } };
		const video = { type: 'video', site: 'Example', title: 'A talk', desc: '', url: 'https://example.org/v', media: s.vid(93, { url: '/files/lpv' }) };
		const lp = (x: unknown) => x as NonNullable<ChatMessage['link_preview']>;
		show([s.photo(10), s.msg(20, { content_type: 'text', text: 'https://t.me/example/1', media: null, link_preview: lp(album) }), s.msg(30, { content_type: 'text', text: 'https://example.org/v', media: null, link_preview: lp(video) })]);
		fireEvent.click(within(document.querySelector('#m20 .c-lp') as HTMLElement).getAllByRole('link', { name: 'Photo' })[0]!);
		expect(viewer()).toBeNull();
		expect(screen.getByRole('dialog', { name: 'Media viewer' }).querySelector('img')!.getAttribute('src')).toBe('/files/lp1');
		key('Escape');
		fireEvent.click(within(document.querySelector('#m30 .c-lp') as HTMLElement).getByRole('link', { name: 'Video' }));
		expect(viewer()).toBeNull();
		expect(screen.getByRole('dialog', { name: 'Media viewer' }).querySelector('video')!.getAttribute('src')).toBe('/files/lpv');
	});

	it('is not a GIF or a video note, which keep the lightbox', () => {
		const s = sample();
		show([s.photo(10), s.msg(20, { content_type: 'video_note', media: s.vid(20, { round: true }) })]);
		fireEvent.click(within(document.getElementById('m20')!).getByRole('link', { name: 'Video' }));
		expect(viewer()).toBeNull();
		expect(screen.getByRole('dialog', { name: 'Media viewer' })).toBeTruthy();
	});
});

// happy-dom's WheelEvent takes no modifier keys or position: set here.
function wheel(el: Element, o: { deltaY: number; ctrlKey?: boolean }) {
	const e = new WheelEvent('wheel', { bubbles: true, cancelable: true, deltaY: o.deltaY });
	Object.defineProperty(e, 'ctrlKey', { value: !!o.ctrlKey });
	let r = true;
	act(() => { r = el.dispatchEvent(e); });
	return r;
}

describe('zoom', () => {
	const btn = (name: string) => within(viewer()!).getByRole('button', { name }) as HTMLButtonElement;
	const photo = () => stage().querySelector('img')!;
	const scale = () => Number(/scale\(([\d.]+)\)/.exec(photo().style.transform)?.[1] ?? 1);
	const shown = () => { fireEvent.load(photo()); };

	it('zooms a photo once shown; one loading or failed and a video do not', () => {
		const s = sample();
		show([s.video(5), s.photo(10, {}, { stored: false, url: '/files/tg10', thumb: '/files/tg10' }), s.photo(20)]);
		openAt(10);
		expect(btn('Zoom in').disabled).toBe(true);
		expect(btn('Zoom out').disabled).toBe(true);
		key('+');
		expect(photo().style.transform).toBe('');
		fireEvent.error(photo());
		expect(btn('Zoom in').disabled).toBe(true);
		key('ArrowLeft');
		expect(btn('Zoom in').disabled).toBe(true);
		key('ArrowRight');
		key('ArrowRight');
		expect(btn('Zoom in').disabled).toBe(true);
		shown();
		expect(btn('Zoom in').disabled).toBe(false);
		fireEvent.click(btn('Zoom in'));
		expect(scale()).toBe(1.25);
		expect(btn('Zoom out').disabled).toBe(false);
	});

	it('pans by a drag when zoomed, which neither steps nor closes, and a step starts the next photo fitted', () => {
		const s = sample();
		show([s.photo(10), s.photo(20), s.photo(30)]);
		openAt(20);
		shown();
		key('=');
		expect(scale()).toBe(1.25);
		press(stage(), [400, 300], [100, 300]);
		press(stage(), [20, 300], [300, 300]);
		expect(viewer()).toBeTruthy();
		expect(photo().getAttribute('src')).toBe('/files/p20');
		key('ArrowRight');
		expect(photo().getAttribute('src')).toBe('/files/p30');
		expect(photo().style.transform).toBe('');
		shown();
		expect(btn('Zoom out').disabled).toBe(true);
		// Fitted, a swipe steps again.
		press(stage(), [400, 300], [100, 300]);
		expect(photo().getAttribute('src')).toBe('/files/p30');
		press(stage(), [100, 300], [400, 300]);
		expect(photo().getAttribute('src')).toBe('/files/p20');
	});

	it('steps by a swipe begun while the photo loaded', () => {
		const s = sample();
		show([s.photo(10), s.photo(20), s.photo(30)]);
		openAt(20);
		fireEvent.pointerDown(stage(), { pointerId: 1, isPrimary: true, clientX: 400, clientY: 300 });
		shown();
		fireEvent.pointerMove(stage(), { pointerId: 1, clientX: 250, clientY: 300 });
		fireEvent.pointerUp(stage(), { pointerId: 1, clientX: 100, clientY: 300 });
		expect(photo().getAttribute('src')).toBe('/files/p30');
	});

	it('takes + - 0 and Shift+arrows when zoomed; plain arrows step', () => {
		const s = sample();
		show([s.photo(10), s.photo(20), s.photo(30)]);
		openAt(20);
		shown();
		for (const [k, v] of Object.entries({ offsetWidth: 400, offsetHeight: 300 })) Object.defineProperty(photo(), k, { configurable: true, value: v });
		fireEvent.keyDown(window, { key: '+', shiftKey: true });
		key('+');
		expect(scale()).toBeCloseTo(1.5625);
		key('-');
		expect(scale()).toBe(1.25);
		const x = () => Number(/translate\((-?[\d.]+)px/.exec(photo().style.transform)?.[1] ?? 0);
		const was = x();
		fireEvent.keyDown(window, { key: 'ArrowRight', shiftKey: true });
		expect(photo().getAttribute('src')).toBe('/files/p20');
		expect(x()).toBe(was - 80);
		key('0');
		expect(photo().style.transform).toBe('');
		// Fitted, Shift+arrows step as the arrows do.
		fireEvent.keyDown(window, { key: 'ArrowRight', shiftKey: true });
		expect(photo().getAttribute('src')).toBe('/files/p30');
	});

	it('zooms by the wheel over the photo, and keeps Ctrl+wheel anywhere in the viewer from the page', () => {
		const s = sample();
		show([s.photo(10), s.photo(20)]);
		openAt(20);
		shown();
		expect(wheel(stage(), { deltaY: -100 })).toBe(false);
		expect(scale()).toBe(1.25);
		expect(wheel(strip(), { deltaY: -4, ctrlKey: true })).toBe(false);
		// A plain wheel over the strip scrolls it.
		expect(wheel(strip(), { deltaY: 40 })).toBe(true);
		expect(scale()).toBe(1.25);
	});
});
