// SPDX-License-Identifier: GPL-2.0-or-later
// @vitest-environment happy-dom
// A message whose edits the server hid: it has earlier versions but no
// edit time (edited_at null). The chat and the message page show it as
// edited, the current version without a time, and the versions after
// the first with when the logger saw them ("seen"); a message with an
// edit time keeps its times as edit times.
import { beforeEach, describe, expect, it } from 'vitest';
import { fireEvent, screen, within } from '@testing-library/react';
import { fakeApi, fixture, renderPage, setup } from '../test/page.tsx';
import { HIDDEN_EDIT_TEXT, KINDS_GROUP, sampleOf } from '../../standin/kinds.ts';
import { chatStream } from '../../../mockup/src/data/messages.js';
import { dateTime } from '../format.ts';
import type { ChatProps } from './chat.tsx';
import type { MessageProps } from './message.tsx';
import type { ChatMessage } from '../types.ts';

beforeEach(setup);

const url = `/groups/${KINDS_GROUP.id}/chat`;
const chatPage = () => fixture<ChatProps>(url);
const hiddenOf = (msgs: ChatMessage[]) => msgs.find((m) => m.text === HIDDEN_EDIT_TEXT)!;
// A text message with an edit time and an earlier version.
const datedOf = (msgs: ChatMessage[]) => msgs.find((m) => m.content_type === 'text' && m.edited_at !== null && m.edits.length > 0)!;
const bubbleOf = (m: { message_id: number }) => document.getElementById(`m${m.message_id}`)!;
const openEdits = (m: { message_id: number }) => {
	const b = bubbleOf(m);
	fireEvent.click(within(b).getByRole('button', { name: /edited/ }));
	return b.querySelector('.c-edits') as HTMLElement;
};
// The time label of each version in the chat's list, the current last.
const labels = (list: HTMLElement) => [...list.querySelectorAll(':scope > div > .c-sub:first-child')].map((s) => s.textContent);
const hm = (iso: string) => new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', timeZone: chatPage().viewer.timezone || 'Asia/Jakarta' }).format(new Date(iso));

describe('a message whose edits the server hid, in the chat', () => {
	it('shows it edited, the later versions as seen and the current one without a time', () => {
		fakeApi('superadmin');
		const m = hiddenOf(chatPage().props.messages);
		expect(m.edited_at).toBeNull();
		expect(m.edits.length).toBe(2);
		renderPage(url);
		const list = openEdits(m);
		expect(labels(list)).toEqual([hm(m.edits[0]!.at), `seen ${hm(m.edits[1]!.at)}`, '(current)']);
	});

	it('keeps the times of a message with an edit time as edit times', () => {
		fakeApi('superadmin');
		const m = datedOf(chatPage().props.messages);
		renderPage(url);
		const list = openEdits(m);
		expect(labels(list)).toEqual([...m.edits.map((e) => hm(e.at)), `${hm(m.edited_at!)} (current)`]);
	});
});

type Raw = { id: number; message_id: number; chat: { id: number; kind: string } };
const rowId = (pick: (m: ChatMessage) => boolean) => {
	const mid = chatPage().props.messages.find(pick)!.message_id;
	return (chatStream(KINDS_GROUP) as Raw[]).find((r) => r.message_id === mid && !!sampleOf(r))!.id;
};
const openMessage = (id: number) => {
	fakeApi('superadmin');
	renderPage(`/messages/group/${id}`);
	return fixture<MessageProps>(`/messages/group/${id}`).props.message;
};
const history = () => screen.getByText('Edit history').closest('.a-card') as HTMLElement;
const times = () => [...history().querySelectorAll('.a-tl')].map((li) => li.querySelector('time')?.textContent ?? null);
const kv = (key: string) => screen.getAllByText(key).map((dt) => dt.nextElementSibling?.textContent).find(Boolean);

describe('a message whose edits the server hid, on the message page', () => {
	it('shows it edited, the later versions as seen and the current version without a time', () => {
		const m = openMessage(rowId((x) => x.text === HIDDEN_EDIT_TEXT));
		const v = fixture<MessageProps>(`/messages/group/${m.id}`).viewer;
		expect(m.edited).toBe(true);
		expect(m.edited_at).toBeNull();
		expect(screen.getAllByText('edited').length).toBeGreaterThan(0);
		expect(times()).toEqual([dateTime(m.edits[0]!.at, v), `seen ${dateTime(m.edits[1]!.at, v)}`, null]);
		expect(within(history()).getByText('Current version')).toBeTruthy();
		expect(kv('Edited')).toBe('time not known');
	});

	it('keeps the times of a message with an edit time as edit times', () => {
		const m = openMessage(rowId((x) => x.content_type === 'text' && x.edited_at !== null && x.edits.length > 0));
		const v = fixture<MessageProps>(`/messages/group/${m.id}`).viewer;
		expect(times()).toEqual([...m.edits.map((e) => dateTime(e.at, v)), dateTime(m.edited_at!, v)]);
		expect(kv('Edited')).toBe(dateTime(m.edited_at!, v));
	});
});

// The server marks each version a hidden edit brought in (observed), so
// a message with a dated edit and a later hidden one labels each right.
describe('a message mixing a dated edit and a hidden one', () => {
	it('says seen only for the observed version', () => {
		fakeApi('superadmin');
		const page = chatPage();
		const m = datedOf(page.props.messages);
		const later = new Date(Date.parse(m.edits.at(-1)!.at) + 60_000).toISOString();
		const mixed = { ...m, edits: [...m.edits, { ...m.edits.at(-1)!, at: later, observed: true }] };
		const props = { ...page.props, messages: page.props.messages.map((x) => (x.id === m.id ? mixed : x)) };
		renderPage(url, 'superadmin', { props } as never);
		const got = labels(openEdits(m));
		expect(got.slice(0, m.edits.length).every((l) => !l!.startsWith('seen'))).toBe(true);
		expect(got[m.edits.length]).toBe(`seen ${hm(later)}`);
	});
});
