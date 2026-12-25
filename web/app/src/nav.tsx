// SPDX-License-Identifier: GPL-2.0-or-later
// In-app navigation over real URLs: a click on a Link fetches the next
// page's data from /api/page and swaps the page without a reload; back
// and forward do the same. Anything else falls back to a full load.
import { createContext, useCallback, useContext, useEffect, useRef, useState, type AnchorHTMLAttributes, type MouseEvent, type ReactNode } from 'react';
import type { PageData, Viewer } from './page.ts';
import { fetchPage } from './api/page.ts';
import { onGate } from './api/client.ts';

interface Nav {
	page: PageData;
	viewer: Viewer;
	loading: boolean;
	navigate: (to: string, opts?: { replace?: boolean; scroll?: boolean }) => void;
	// Refetch the current page's data in place: no history entry, no
	// scrolling, no loading state. Dropped if a navigation starts.
	refresh: () => Promise<void>;
	// Change the address in place, without fetching: for state a page
	// keeps in its URL and draws itself (an open preview). The page data
	// keeps its props and takes the new url, so the next setQuery, a
	// refresh and a reload all see it. No history entry.
	replaceUrl: (to: string) => void;
	// Open a layer over the page (a viewer) that Back closes, as a
	// phone's Back closes it: a history entry of the same URL is pushed
	// for it, and Back then calls onBack instead of loading a page. A
	// navigation from inside it closes it too, its entry taken over.
	openLayer: (onBack: () => void) => Layer;
}

// An open layer. close() takes its history entry away again
// (history.back()), so one Back after it leaves the page as before;
// onBack runs once the entry is gone, then `then`.
export interface Layer { close: (then?: () => void) => void }

type OpenLayer = { id: number; onBack: () => void; closing: boolean; then?: () => void };
// A layer's history entry: its state names it.
const layerEntry = () => (history.state as { tgdLayer?: number } | null)?.tgdLayer !== undefined;

const Ctx = createContext<Nav | null>(null);

// A page's URL without a fragment: fragments stay in the browser.
const noHash = (u: string) => u.split('#')[0] ?? '';

export function NavProvider({ initial, children }: { initial: PageData; children: ReactNode }) {
	const [page, setPage] = useState(initial);
	const [loading, setLoading] = useState(false);
	const abort = useRef<AbortController | null>(null);
	const quiet = useRef<AbortController | null>(null);
	const current = useRef(initial.url);
	const layer = useRef<OpenLayer | null>(null);
	const layers = useRef(0);
	// Whether the entry shown is a layer's, also one whose layer is gone.
	const onLayer = useRef(false);

	const load = useCallback(async (url: string, push: 'push' | 'replace' | 'none', scroll: boolean) => {
		abort.current?.abort();
		quiet.current?.abort();
		const ac = new AbortController();
		abort.current = ac;
		setLoading(true);
		try {
			const r = await fetchPage(url, ac.signal);
			if (r.kind === 'reload') {
				location.assign(url);
				return;
			}
			// The address bar shows the URL the server answered with: it
			// translates old (Drogon) list URLs to the current ones.
			const shown = noHash(r.page.url) || url;
			if (push === 'push') history.pushState(null, '', shown);
			else if (push === 'replace' || shown !== url) history.replaceState(null, '', shown);
			if (push !== 'none') onLayer.current = false;
			current.current = r.page.url;
			setPage(r.page);
			if (scroll) scrollTo(0, 0);
		} catch (e) {
			if ((e as Error).name !== 'AbortError') location.assign(url);
		} finally {
			if (abort.current === ac) setLoading(false);
		}
	}, []);

	// The first page, rendered by the server for an old URL, names the
	// current one: show that, keeping the address bar's own #anchor (a
	// page may already have consumed and removed it, as the set-password
	// token, so it is never taken from the page data).
	useEffect(() => {
		const want = noHash(initial.url);
		if (want && location.pathname + location.search !== want) history.replaceState(null, '', want + location.hash);
	}, []);

	useEffect(() => {
		const onPop = () => {
			const was = onLayer.current;
			onLayer.current = layerEntry();
			// Back from a layer, or its own close(): only the layer goes.
			const l = layer.current;
			if (l) {
				layer.current = null;
				l.onBack();
				l.then?.();
				return;
			}
			// Onto or off a layer's entry left behind (Forward to it, or
			// Back from it): the page is the same one.
			const url = location.pathname + location.search;
			if ((was || onLayer.current) && url === noHash(current.current)) return;
			void load(url, 'none', false);
		};
		addEventListener('popstate', onPop);
		return () => removeEventListener('popstate', onPop);
	}, [load]);

	const navigate = useCallback((to: string, opts: { replace?: boolean; scroll?: boolean } = {}) => {
		const scroll = opts.scroll ?? !opts.replace;
		const l = layer.current;
		if (l && !l.closing) {
			// From inside a layer: a new page takes the layer's entry, as
			// the push it would have been; a page in place of this one
			// waits until the entry is gone.
			if (opts.replace) {
				l.closing = true;
				l.then = () => void load(to, 'replace', scroll);
				history.back();
				return;
			}
			layer.current = null;
			l.onBack();
			void load(to, 'replace', scroll);
			return;
		}
		void load(to, opts.replace ? 'replace' : 'push', scroll);
	}, [load]);

	const openLayer = useCallback((onBack: () => void): Layer => {
		const id = ++layers.current;
		// One at a time: a layer still open is closed in place.
		const old = layer.current;
		if (old && !old.closing) old.onBack();
		if (!old) history.pushState({ tgdLayer: id }, '', location.href);
		else history.replaceState({ tgdLayer: id }, '', location.href);
		onLayer.current = true;
		const l: OpenLayer = { id, onBack, closing: false };
		layer.current = l;
		return {
			close: (then) => {
				if (layer.current !== l || l.closing) return;
				l.closing = true;
				l.then = then;
				history.back();
			},
		};
	}, []);

	const refresh = useCallback(async () => {
		const url = current.current;
		quiet.current?.abort();
		const ac = new AbortController();
		quiet.current = ac;
		try {
			const r = await fetchPage(url, ac.signal);
			// A page that now needs a full load (signed out, no longer a
			// React page) is left alone until the next navigation.
			if (r.kind === 'page' && !ac.signal.aborted && current.current === url) setPage(r.page);
		} catch { /* the next event or poll tries again */ }
	}, []);

	const replaceUrl = useCallback((to: string) => {
		const url = noHash(to);
		history.replaceState(null, '', url);
		current.current = url;
		setPage((p) => ({ ...p, url }));
	}, []);

	useEffect(() => {
		onGate(() => void refresh());
		return () => onGate(null);
	}, [refresh]);

	return <Ctx.Provider value={{ page, viewer: page.viewer, loading, navigate, refresh, replaceUrl, openLayer }}>{children}</Ctx.Provider>;
}

export function useNav(): Nav {
	const v = useContext(Ctx);
	if (!v) throw new Error('useNav outside NavProvider');
	return v;
}

// The current URL's query, from the page data so server and client agree.
export function useQueryParams(): URLSearchParams {
	const { page } = useNav();
	return new URL(page.url, 'http://x').searchParams;
}

export function setQuery(url: string, patch: Record<string, string | number | undefined | null>): string {
	const u = new URL(url, 'http://x');
	for (const [k, v] of Object.entries(patch)) {
		if (v === undefined || v === null || v === '') u.searchParams.delete(k);
		else u.searchParams.set(k, String(v));
	}
	const q = u.searchParams.toString();
	return u.pathname + (q ? '?' + q : '');
}

export function Link({ to, children, onClick, ...rest }: { to: string; children?: ReactNode } & AnchorHTMLAttributes<HTMLAnchorElement>) {
	const { navigate } = useNav();
	return (
		<a
			href={to}
			onClick={(e: MouseEvent<HTMLAnchorElement>) => {
				onClick?.(e);
				if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
				e.preventDefault();
				navigate(to);
			}}
			{...rest}
		>
			{children}
		</a>
	);
}
