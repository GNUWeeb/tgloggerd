// SPDX-License-Identifier: GPL-2.0-or-later
// @vitest-environment happy-dom
// A layer over the page (a viewer) that a phone's Back closes: opening
// it pushes a history entry of the same URL; Back closes it without
// loading a page; closing it otherwise takes the entry away, so the
// next Back leaves the page as before; a link inside it takes over its
// entry.
import { beforeEach, describe, expect, it } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useState } from 'react';
import { NavProvider, useNav, type Layer } from './nav.tsx';
import { callsTo, fakeApi, fixture, setup } from './test/page.tsx';

beforeEach(setup);

const BASE = '/groups';

function Probe() {
	const { openLayer, navigate, page } = useNav();
	const [layer, setLayer] = useState<Layer | null>(null);
	const [then, setThen] = useState(0);
	return (
		<div>
			<span data-testid="url">{page.url}</span>
			<button type="button" onClick={() => setLayer(openLayer(() => setLayer(null)))}>open</button>
			{layer && (
				<div role="dialog" aria-label="layer">
					{/* Twice, as a double Esc: the second does nothing more. */}
					<button type="button" onClick={() => { layer.close(() => setThen((n) => n + 1)); layer.close(() => setThen((n) => n + 1)); }}>close</button>
					<button type="button" onClick={() => navigate('/users')}>link</button>
					<button type="button" onClick={() => navigate('/groups?q=x', { replace: true })}>replace</button>
				</div>
			)}
			<span data-testid="then">{then}</span>
		</div>
	);
}

function show() {
	history.replaceState({ base: true }, '', BASE);
	const calls = fakeApi('superadmin');
	render(<NavProvider initial={fixture(BASE)}><Probe /></NavProvider>);
	return calls;
}
const layer = () => screen.queryByRole('dialog', { name: 'layer' });
const pages = (calls: ReturnType<typeof fakeApi>) => callsTo(calls, 'GET', /^\/api\/page/);
const back = async () => { await act(async () => { history.back(); }); };

describe('a layer over the page', () => {
	it('pushes an entry of the same URL, which Back closes without loading a page', async () => {
		const calls = show();
		const n = history.length;
		fireEvent.click(screen.getByText('open'));
		expect(history.length).toBe(n + 1);
		expect(location.pathname + location.search).toBe(BASE);
		await back();
		await waitFor(() => expect(layer()).toBeNull());
		expect(history.state).toEqual({ base: true });
		expect(pages(calls)).toEqual([]);
	});

	it('takes its entry away when closed otherwise, then runs what follows', async () => {
		const calls = show();
		fireEvent.click(screen.getByText('open'));
		fireEvent.click(screen.getByText('close'));
		await waitFor(() => expect(layer()).toBeNull());
		expect(history.state).toEqual({ base: true });
		expect(screen.getByTestId('then').textContent).toBe('1');
		// Forward onto the entry left behind, and Back off it: the same page.
		await act(async () => { history.forward(); });
		await back();
		expect(history.state).toEqual({ base: true });
		expect(pages(calls)).toEqual([]);
	});

	it('gives its entry to a page a link inside it opens', async () => {
		const calls = show();
		const n = history.length;
		fireEvent.click(screen.getByText('open'));
		fireEvent.click(screen.getByText('link'));
		expect(layer()).toBeNull();
		await waitFor(() => expect(screen.getByTestId('url').textContent).toBe('/users'));
		expect(history.length).toBe(n + 1);
		expect(location.pathname).toBe('/users');
		await back();
		await waitFor(() => expect(screen.getByTestId('url').textContent).toBe(BASE));
		expect(history.state).toEqual({ base: true });
		expect(pages(calls).map((c) => c.path)).toEqual(['/api/page/users', '/api/page/groups']);
	});

	it('takes its entry away before a page in place of this one', async () => {
		const calls = show();
		fireEvent.click(screen.getByText('open'));
		fireEvent.click(screen.getByText('replace'));
		await waitFor(() => expect(screen.getByTestId('url').textContent).toBe('/groups?q=x'));
		expect(layer()).toBeNull();
		expect(history.state).toBeNull();
		expect(pages(calls)).toHaveLength(1);
	});
});
