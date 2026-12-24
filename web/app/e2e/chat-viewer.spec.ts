// SPDX-License-Identifier: GPL-2.0-or-later
// The chat's photo and video viewer in a real browser: opened from a
// photo in the chat, it steps older and newer past the first window of
// the chat's photos (only=media), by the keys on a desktop and by a
// swipe at a phone's width, and closes, also on Back.
import type { APIRequestContext, Page } from '@playwright/test';
import { test, expect } from './fixtures.ts';

const G = -1001669109501;
type Item = { message_id?: number; kind?: string; url: string | null; stored: boolean };
type M = { message_id: number; content_type: string; album: Item[]; media: Item | null; deleted_at: string | null };

// Every photo and video of the chat, oldest first, as the viewer
// flattens them, from the stand-in's windows of them.
async function allMedia(request: APIRequestContext): Promise<{ msgs: M[]; items: { key: number; msg: M; m: Item }[] }> {
	const msgs: M[] = [];
	for (let before = ''; ;) {
		const w = await (await request.get(`/api/chats/group/${G}/messages?only=media&limit=30${before}`, { headers: { cookie: 'tgd_as=superadmin' } })).json() as { messages: M[]; has_older: boolean };
		msgs.unshift(...w.messages);
		if (!w.has_older || !w.messages.length) break;
		before = `&before=${w.messages[0]!.message_id}`;
	}
	const items = msgs.flatMap((msg) => [msg.media!, ...msg.album].map((m, i) => ({ key: i === 0 ? m.message_id ?? msg.message_id : m.message_id!, msg, m }))
		.filter((x) => ['photo', 'video'].includes(x.m.kind ?? x.msg.content_type)));
	return { msgs, items };
}

// Opens the viewer at the newest stored photo of the chat's newest page.
async function openNewest(page: Page, request: APIRequestContext) {
	const all = await allMedia(request);
	const msg = all.msgs.filter((m) => m.content_type === 'photo' && !m.album.length && m.media!.stored && !m.deleted_at).at(-1)!;
	await page.goto(`/groups/${G}/chat`);
	await expect(page.locator('.a-livestate')).toBeVisible();
	await page.locator(`#m${msg.message_id}`).getByRole('link', { name: 'Photo' }).click();
	const viewer = page.getByRole('dialog', { name: 'Photos and videos' });
	await expect(viewer.locator('.a-carousel-stage img')).toHaveAttribute('src', msg.media!.url!);
	return { ...all, msg, viewer };
}

const at = (page: Page) => page.getByRole('group', { name: 'Photos and videos of the chat' }).evaluate((s) => [...s.querySelectorAll('button')].findIndex((b) => b.getAttribute('aria-current') === 'true'));
const count = (page: Page) => page.getByRole('group', { name: 'Photos and videos of the chat' }).locator('button').count();

// Do `step` until `done`, a bounded number of times: a step at the end
// held waits there for the next window.
async function until(page: Page, step: () => Promise<void>, done: () => Promise<boolean>) {
	for (let k = 0; k < 300 && !(await done()); k++) {
		await step();
		await page.waitForTimeout(40);
	}
	expect(await done()).toBe(true);
}

test('steps older and newer past the first window with the keys, and closes', async ({ page, request }) => {
	// Some seventy steps, each a render, on a loaded host.
	test.setTimeout(120_000);
	await page.setViewportSize({ width: 1280, height: 800 });
	const asked: string[] = [];
	page.on('request', (r) => { const u = new URL(r.url()); if (u.searchParams.get('only') === 'media') asked.push(u.search); });
	const { items, msg, viewer } = await openNewest(page, request);
	expect(items.length, 'more photos than one window').toBeGreaterThan(30);
	const older = viewer.getByRole('button', { name: 'Older' });
	const newer = viewer.getByRole('button', { name: 'Newer' });
	// Older to the oldest, the windows before loading as it nears them.
	await until(page, () => page.keyboard.press('ArrowLeft'), async () => (await older.isDisabled()) && (await count(page)) === items.length);
	expect(await at(page)).toBe(0);
	expect(asked.some((q) => q.includes('before='))).toBe(true);
	// The oldest item, below it its message's date and "Show in chat".
	await expect(viewer.getByRole('link', { name: 'Show in chat' })).toHaveAttribute('href', `/groups/${G}/chat?at=${items[0]!.msg.message_id}`);
	// Newer back to the newest.
	await until(page, () => page.keyboard.press('ArrowRight'), () => newer.isDisabled());
	expect(await at(page)).toBe(items.length - 1);
	await expect(viewer.getByRole('link', { name: 'Show in chat' })).toHaveAttribute('href', `/groups/${G}/chat?at=${items.at(-1)!.msg.message_id}`);
	await page.keyboard.press('Escape');
	await expect(viewer).toHaveCount(0);
	expect(new URL(page.url()).pathname).toBe(`/groups/${G}/chat`);
	// Back closes it, staying on the chat.
	await page.locator(`#m${msg.message_id}`).getByRole('link', { name: 'Photo' }).click();
	await expect(viewer).toBeVisible();
	await page.goBack();
	await expect(viewer).toHaveCount(0);
	expect(new URL(page.url()).pathname).toBe(`/groups/${G}/chat`);
	await expect(page.locator(`#m${msg.message_id}`)).toBeVisible();
});

test.describe('at a phone\'s width', () => {
	test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

	test('a swipe steps older and newer, past the first window, and the close button closes', async ({ page, request }) => {
		test.setTimeout(120_000);
		const { items, msg, viewer } = await openNewest(page, request);
		const stage = viewer.locator('.a-carousel-stage');
		const box = (await stage.boundingBox())!;
		const cdp = await page.context().newCDPSession(page);
		const y = box.y + box.height / 2;
		// A finger across the stage: rightwards shows an older item.
		const swipe = async (from: number, to: number) => {
			await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: from, y }] });
			for (let k = 1; k <= 5; k++) await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: from + ((to - from) * k) / 5, y }] });
			await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
		};
		const start = await at(page);
		await swipe(80, 320);
		await expect.poll(() => at(page)).toBe(start - 1);
		// On older, past the window of photos around the one opened.
		const around = ((await (await request.get(`/api/chats/group/${G}/messages?only=media&limit=30&around=${msg.message_id}`, { headers: { cookie: 'tgd_as=superadmin' } })).json()) as { messages: M[] }).messages.map((m) => m.message_id);
		const shown = async () => Number(new URL((await viewer.getByRole('link', { name: 'Show in chat' }).getAttribute('href'))!, 'http://x').searchParams.get('at'));
		await until(page, () => swipe(80, 320), async () => !around.includes(await shown()));
		// And newer again.
		const here = await at(page);
		await swipe(320, 80);
		await expect.poll(() => at(page)).toBe(here + 1);
		expect(items.length).toBeGreaterThan(30);
		await viewer.getByRole('button', { name: 'Close' }).click();
		await expect(viewer).toHaveCount(0);
	});
});
