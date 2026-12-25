// SPDX-License-Identifier: GPL-2.0-or-later
// The profile photo carousel's strip of thumbnails in a real browser,
// with more photos than fit across: its first and last thumbnails can
// both be reached, and the current one is in view on open and after a
// step (Home, End, an arrow).
import type { Locator, Page } from '@playwright/test';
import { test, expect } from './fixtures.ts';

type Item = { id: number; at: string; url: string | null; file_id: number | null; video_url: string | null; video_file_id: number | null };

// A user whose history has a photo change, its carousel opened from
// there; its photos are padded with older copies of a still, so the
// strip overflows.
async function open(page: Page, extra: number) {
	const rows = (await (await page.request.get('/api/page/users')).json()).props.rows as { id: number }[];
	for (const r of rows) {
		const res = await page.request.get(`/api/users/${r.id}/photos`);
		if (!res.ok()) continue;
		const real = (await res.json()) as { items: Item[]; current_id: number | null };
		const still = real.items.find((x) => x.url && !x.video_url && !x.url.includes('standin-gone-'));
		const shown = ((await (await page.request.get(`/api/users/${r.id}/history?limit=500`)).json()).entries as { photo_id?: number }[]).filter((e) => e.photo_id !== undefined);
		const first = shown.findIndex((e) => real.items.some((x) => x.id === e.photo_id));
		if (!still || first < 0) continue;
		const pad = Array.from({ length: extra }, (_, i) => ({ ...still, id: 900000 + i, at: `2020-01-01T00:${String(i % 60).padStart(2, '0')}:00Z` }));
		const items = [...real.items, ...pad];
		await page.route(`**/api/users/${r.id}/photos`, (route) => route.fulfill({ json: { ...real, items } }));
		await page.goto(`/users/${r.id}/history`);
		await page.locator('.a-timeline').getByRole('button', { name: /^Show this photo/ }).nth(first).click();
		const box = page.getByRole('dialog', { name: /^Photos of / });
		const k = items.findIndex((x) => x.id === shown[first]!.photo_id);
		await expect(box.locator('.a-carousel-count')).toContainText(`${k + 1} of ${items.length}`);
		return { box, strip: box.getByRole('group', { name: 'All photos' }), n: items.length };
	}
	throw new Error('no user with a photo change in the stand-in');
}

// Whether a thumbnail lies wholly inside the strip's visible width.
async function inView(strip: Locator, b: Locator) {
	const sr = (await strip.boundingBox())!, br = (await b.boundingBox())!;
	return br.x >= sr.x - 0.5 && br.x + br.width <= sr.x + sr.width + 0.5;
}

const current = (strip: Locator) => strip.locator('button[aria-current="true"]');

test('reaches the first and the last thumbnail of a strip that overflows, and keeps the current one in view', async ({ page }) => {
	await page.setViewportSize({ width: 1280, height: 800 });
	const { box, strip, n } = await open(page, 100);
	const buttons = strip.getByRole('button');
	await expect(buttons).toHaveCount(n);
	// It overflows.
	expect(await strip.evaluate((s) => s.scrollWidth > s.clientWidth)).toBe(true);
	// The current one is in view on open.
	await expect.poll(async () => inView(strip, current(strip))).toBe(true);
	// Scrolled to its start, the first thumbnail is there whole; to its
	// end, the last.
	await strip.evaluate((s) => { s.scrollLeft = 0; });
	expect(await inView(strip, buttons.first())).toBe(true);
	await strip.evaluate((s) => { s.scrollLeft = s.scrollWidth; });
	expect(await inView(strip, buttons.last())).toBe(true);
	// After a step, the current one comes into view again.
	const count = box.locator('.a-carousel-count');
	await page.keyboard.press('End');
	await expect(count).toContainText(`${n} of ${n}`);
	await expect.poll(async () => inView(strip, current(strip))).toBe(true);
	await page.keyboard.press('Home');
	await expect(count).toContainText(`1 of ${n}`);
	await expect.poll(async () => inView(strip, current(strip))).toBe(true);
	expect(await strip.evaluate((s) => s.scrollLeft)).toBe(0);
	for (let i = 0; i < 40; i++) await page.keyboard.press('ArrowRight');
	await expect(count).toContainText(`41 of ${n}`);
	await expect.poll(async () => inView(strip, current(strip))).toBe(true);
});

test('centres a strip that fits', async ({ page }) => {
	await page.setViewportSize({ width: 1280, height: 800 });
	// A few: the stand-in's own, and two more so it has a strip.
	const { strip } = await open(page, 2);
	const gap = await strip.evaluate((s) => {
		const sr = s.getBoundingClientRect();
		const bs = [...s.querySelectorAll('button')].map((b) => b.getBoundingClientRect());
		return { left: bs[0]!.left - sr.left, right: sr.right - bs.at(-1)!.right };
	});
	expect(Math.abs(gap.left - gap.right)).toBeLessThan(2);
});
