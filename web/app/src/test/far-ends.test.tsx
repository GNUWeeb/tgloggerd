// SPDX-License-Identifier: GPL-2.0-or-later
// @vitest-environment happy-dom
// A page test that renders a list which loads its next page by itself
// (the files grid, a group's Files tab) makes no request it did not ask
// for: happy-dom lays nothing out, and setup() places those lists' ends
// far below the window, so a test without a fake fetch leaves the
// network guard (no-network.ts) untouched.
import { beforeEach, describe, expect, it } from 'vitest';
import { act } from '@testing-library/react';
import { renderPage, setup } from './page.tsx';
import { refusedUrls } from './no-network.ts';
import { FILES_GROUP } from '../../standin/groupfiles.ts';

beforeEach(setup);

const settle = () => act(() => new Promise<void>((r) => setTimeout(r, 50)));

describe('lists that load their next page by themselves', () => {
	it('leave the files grid at its first batch', async () => {
		const before = refusedUrls.length;
		renderPage('/files');
		await settle();
		expect(refusedUrls.slice(before)).toEqual([]);
	});

	it('leave a group\'s Files tab at its first page', async () => {
		const before = refusedUrls.length;
		renderPage(`/groups/${FILES_GROUP.id}/files`);
		await settle();
		expect(refusedUrls.slice(before)).toEqual([]);
	});
});
