// SPDX-License-Identifier: GPL-2.0-or-later
// The chat's photo and video viewer, as Telegram Desktop's: a message's
// own photo or video clicked in the chat opens over the page, and the
// arrows (buttons and keys), a swipe and the strip of thumbnails below
// step through the chat's photos and videos, older to the left, newer
// to the right; albums are flattened, each item keyed by its message id.
// It opens at once from the chat's own messages, then loads the chat's
// photos and videos around the item (only=media) and, ahead of either
// end, those before and after, in the chat's topic when it shows one.
// Esc, the close button, a click beside the media and Back close it.
// A photo shown zooms and pans (ui/zoom.ts): while zoomed a drag pans
// instead of swiping, and a step starts the next one fitted.
//
// It fetches from Telegram only what the chat itself would: the photo
// shown, also an unstored small one, as the chat draws it, once it has
// been shown a moment (stepping past it fetches nothing); with media
// loaded on click, and for a big file, an unstored photo waits for its
// button. Videos wait for their play button, all but the one opened at;
// a neighbour's picture is preloaded only when stored, and the strip
// shows a stored photo, else a blurred preview, else an icon.
import { createContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type PointerEvent } from 'react';
import { createPortal } from 'react-dom';
import { ChevronLeft, ChevronRight, CloudDownload, CloudOff, ExternalLink, Image as ImageIcon, ImageOff, LoaderCircle, MessageSquare, Play, Trash2, X, ZoomIn, ZoomOut } from 'lucide-react';
import { useScrollLock } from '../ui/scrollLock.ts';
import { swipeOf, useBesideClick, usePageZoomGuard, useZoom } from '../ui/zoom.ts';
import { FetchButton, needsFetch, useFetched } from '../ui/fetchfile.tsx';
import { deletedTag } from '../ui/deletion.ts';
import { RichText, type RichChat } from '../ui/richtext.tsx';
import { loggerName } from '../ui/logger.ts';
import { Link } from '../nav.tsx';
import { bytes, dateTime } from '../format.ts';
import { duration } from '../ui/media.tsx';
import { NOT_AVAILABLE, usePhotoState } from '../ui/PhotoImg.tsx';
import { fetchChatWindow } from '../api/chat.ts';
import { plainClick, stillOf, viewerItems, type Media, type ViewerItem } from './chat-media.tsx';
import type { Viewer } from '../page.ts';
import type { ChatMessage } from '../types.ts';

// What the chat view provides its messages' bubbles: open the viewer at
// an item of a message. Only a message's own media takes it (chat.tsx),
// so link previews, paid media and rich blocks keep the lightbox.
export const ChatMediaOpen = createContext<((msg: ChatMessage, key: number) => void) | null>(null);

const SWIPE = 50;
// Stored photos in the strip load near the current item only.
const NEAR = 6;
// Messages a window asks for, and how near an end the next window is
// asked for.
export const MEDIA_WINDOW = 30;
export const AHEAD = 5;

// The items of these messages in chat order: by message, then by the
// position in its album (an item's own id need not follow its album's).
// Deleted ones only when the chat shows them, and always the one kept.
// An item comes once: an album whose first items are not photos starts
// at another id in a window of photos than in the chat's.
export function flatten(msgs: readonly ChatMessage[], showDeleted: boolean, keep: number): ViewerItem[] {
	const seen = new Set<number>();
	return msgs.flatMap(viewerItems).filter((x) => !seen.has(x.key) && !!seen.add(x.key) && (showDeleted || !x.deleted || x.key === keep));
}

// The photo and video messages of chat windows, oldest first, one per
// id; a later window's copy replaces an earlier one's. Those with
// nothing to show stay, as the ends the next windows go on from.
export function mediaMessages(...wins: (readonly ChatMessage[])[]): ChatMessage[] {
	const by = new Map<number, ChatMessage>();
	for (const w of wins) for (const m of w) if (m.content_type === 'photo' || m.content_type === 'video' || viewerItems(m).length) by.set(m.message_id, m);
	return [...by.values()].sort((a, b) => a.message_id - b.message_id);
}

// The cursor after a message: an album's last item's id, as after the
// album's own id the album comes again.
const lastId = (m: ChatMessage) => m.album.at(-1)?.message_id ?? m.message_id;

// Who sent it, as the chat's bubble names them: the chat it posted as,
// a sender (linked unless hidden), or the logging account.
function Sender({ msg, v }: { msg: ChatMessage; v: Viewer }) {
	if (msg.sender_chat) return <Link to={`/groups/${msg.sender_chat.id}`}>{msg.sender_chat.title}</Link>;
	const s = msg.sender;
	if (!s) return <span>{loggerName(v)}</span>;
	return s.id !== 0 ? <Link to={`/users/${s.id}`}>{s.name}</Link> : <span>{s.name}</span>;
}

// The blurred preview, inline, behind a note or a play button.
const blur = (m: Media) => (m.minithumb ? { backgroundImage: `url("${m.minithumb}")` } : undefined);

// How long an unstored photo is shown before it loads from Telegram:
// racing past it fetches nothing.
export const SETTLE_MS = 400;

// What the stage's photo needs of the zoom: its transform, and where to
// report its img while it is shown (null for anything else).
type Zooming = { style: CSSProperties | undefined; onImg: (img: HTMLImageElement | null) => void };

// A photo on the stage over its blurred preview: a spinner while it
// loads, and a note if it cannot (Telegram no longer has it). It zooms
// once shown.
function StagePhoto({ m, alt, zoom }: { m: Media; alt: string; zoom: Zooming }) {
	const src = m.url!;
	const { state, ref, onLoad, onError } = usePhotoState(src);
	const report = useRef(zoom.onImg);
	report.current = zoom.onImg;
	useEffect(() => {
		if (state !== 'shown') return;
		report.current(ref.current);
		return () => report.current(null);
	}, [state]);
	const box = <div className={`a-carousel-note c-mv-missing ${m.minithumb ? 'c-blurred' : ''}`} style={blur(m)} />;
	if (state === 'failed') {
		return <div className={`a-carousel-note c-mv-missing ${m.minithumb ? 'c-blurred' : ''}`} style={blur(m)} role="img" aria-label={NOT_AVAILABLE} title={NOT_AVAILABLE}><ImageOff size={28} aria-hidden="true" /><span>{NOT_AVAILABLE}</span></div>;
	}
	return (
		<>
			<img ref={ref} className={`a-carousel-img${state === 'loading' ? ' loading' : ''}`} src={src} alt={alt} draggable={false} onLoad={onLoad} onError={onError} style={{ ...(m.w && m.h ? { aspectRatio: `${m.w} / ${m.h}` } : {}), ...zoom.style }} />
			{state === 'loading' && <div className="c-mv-wait">{box}<span className="c-mv-spin" role="status" aria-label="Loading the photo"><LoaderCircle size={24} className="a-spin" /></span></div>}
		</>
	);
}

// The item on the stage. opened: the one the viewer opened at, which
// plays by itself. Any other was stepped to: a photo shows, an unstored
// one once shown a moment (allowed: shown before), or with media loaded
// on click once its button is clicked; a video waits for its play
// button.
function Stage({ item, opened, allowed, allow, clickMode, zoom }: { item: ViewerItem; opened: boolean; allowed: boolean; allow: () => void; clickMode: boolean; zoom: Zooming }) {
	const m = useFetched(item.m);
	// Asked for here: "Load from Telegram", or a video's play button.
	const [asked, setAsked] = useState(false);
	const [fresh, setFresh] = useState(false);
	const may = m.stored || opened || allowed || asked || fresh;
	const label = item.kind === 'photo' ? 'Photo' : 'Video';
	const settle = item.kind === 'photo' && !!m.url && !may && !clickMode;
	const allowing = useRef(allow);
	allowing.current = allow;
	useEffect(() => {
		if (!settle) return;
		const t = setTimeout(() => { setAsked(true); allowing.current(); }, SETTLE_MS);
		return () => clearTimeout(t);
	}, [settle]);
	if (!m.url) {
		return (
			<div className={`a-carousel-note c-mv-missing ${m.minithumb ? 'c-blurred' : ''}`} style={blur(m)} role="img" aria-label={`${label}, not stored`}>
				<CloudOff size={28} aria-hidden="true" />
				<span>{m.fetch ? 'On Telegram' : 'Not stored'}{m.size ? ` . ${bytes(m.size)}` : ''}</span>
				{needsFetch(m) && <FetchButton path={m.fetch!} onDone={() => setFresh(true)} />}
			</div>
		);
	}
	if (item.kind === 'photo') {
		if (!may) {
			return (
				<div className={`a-carousel-note c-mv-missing ${m.minithumb ? 'c-blurred' : ''}`} style={blur(m)}>
					{clickMode && <button type="button" className="a-btn c-mv-load" onClick={() => { setAsked(true); allow(); }}><CloudDownload size={16} />Load from Telegram{m.size ? ` (${bytes(m.size)})` : ''}</button>}
				</div>
			);
		}
		return <StagePhoto m={m} alt={label} zoom={zoom} />;
	}
	// A video plays when opened at, or once its play button is clicked;
	// before that its blurred preview only (its poster may be a cover
	// still on Telegram).
	if (opened || asked || fresh) {
		return <video className="a-carousel-img a-carousel-video" src={m.url} poster={stillOf(m).poster} controls autoPlay playsInline aria-label={label} />;
	}
	return (
		<button type="button" className={`c-mv-still ${m.minithumb ? 'c-blurred' : ''}`} style={{ ...blur(m), ...(m.w && m.h ? { aspectRatio: `${m.w} / ${m.h}` } : {}) }} onClick={() => setAsked(true)} aria-label={m.stored ? 'Play the video' : 'Load the video from Telegram'}>
			<span className="c-playbig">{m.stored ? <Play size={26} fill="currentColor" /> : <CloudDownload size={26} />}</span>
			{m.duration ? <span className="c-dur">{duration(m.duration)}{m.size ? ` . ${bytes(m.size)}` : ''}</span> : null}
		</button>
	);
}

// A thumbnail of the strip, by rule: a stored photo near the current
// item as itself (lazy), else the blurred preview, else an icon; a video
// by its blurred preview (its poster may be a cover still on Telegram).
// With media loaded on click, only blurred previews.
function Thumb({ item, near, clickMode }: { item: ViewerItem; near: boolean; clickMode: boolean }) {
	const m = useFetched(item.m);
	const own = item.kind === 'photo' && m.stored && near && !clickMode ? m.thumb ?? m.url : null;
	const src = own ?? m.minithumb ?? null;
	if (src) return <img src={src} alt="" loading="lazy" draggable={false} />;
	return item.kind === 'photo' ? <ImageIcon size={16} aria-hidden="true" /> : <Play size={16} aria-hidden="true" />;
}

export type ViewerProps = {
	scope: 'group' | 'private';
	chatId: number;
	topic: number | null;
	// The chat's messages when it opened, and the item clicked.
	seed: readonly ChatMessage[];
	start: number;
	v: Viewer;
	chat?: RichChat;
	// The chat's URL at a message, for "Show in chat".
	hrefAt: (messageId: number) => string;
	onClose: () => void;
	onShowInChat: (messageId: number) => void;
};

export function ChatMediaViewer({ scope, chatId, topic, seed, start, v, chat, hrefAt, onClose, onShowInChat }: ViewerProps) {
	const showDeleted = v.chat?.show_deleted !== false;
	const clickMode = v.chat?.media === 'click';
	const [msgs, setMsgs] = useState(() => mediaMessages(seed));
	const items = useMemo(() => flatten(msgs, showDeleted, start), [msgs, showDeleted, start]);
	// Whether more may come before or after what is held; until the
	// window around the item answers, its one request stands for both.
	const [ends, setEnds] = useState({ ready: false, older: true, newer: true });
	const [poke, setPoke] = useState(0);
	const busy = useRef({ older: false, newer: false });
	const msgsRef = useRef(msgs);
	msgsRef.current = msgs;
	const life = useRef<AbortSignal | null>(null);
	useEffect(() => {
		const ac = new AbortController();
		life.current = ac.signal;
		const held = msgsRef.current;
		const clicked = held.find((m) => viewerItems(m).some((x) => x.key === start));
		fetchChatWindow(scope, chatId, { around: clicked?.message_id ?? start }, MEDIA_WINDOW, ac.signal, topic, 'media').then((w) => {
			if (ac.signal.aborted) return;
			const first = w.messages[0], last = w.messages.at(-1);
			const lo = held[0], hi = held.at(-1);
			setMsgs((cur) => mediaMessages(cur, w.messages));
			// A side the chat's own messages reach past the window is not
			// known to end there.
			setEnds({
				ready: true,
				older: !first ? w.has_older : !lo || first.message_id <= lo.message_id ? w.has_older : true,
				newer: !last ? w.has_newer : !hi || last.message_id >= hi.message_id ? w.has_newer : true,
			});
		}, () => { if (!ac.signal.aborted) setEnds((e) => ({ ...e, ready: true })); });
		return () => ac.abort();
	}, []);
	const [at, setAt] = useState(start);
	// Stepped away once: the video opened at no longer plays by itself.
	const [moved, setMoved] = useState(false);
	// Unstored photos a click let load from Telegram: shown again when
	// stepped back to.
	const [allowed, setAllowed] = useState<ReadonlySet<number>>(() => new Set([start]));
	const i = Math.max(0, items.findIndex((x) => x.key === at));
	const cur = items[i];

	// The next window before or after, once the item is this near its
	// end: one request at a time each way. A window with nothing left
	// to show (all deleted, while the chat hides them) brings the end
	// nearer no more, so the next one follows until the chat ends there;
	// an empty one ends it. A failed one is asked again at the next step.
	useEffect(() => {
		const sig = life.current;
		if (!ends.ready || !sig) return;
		const load = (side: 'older' | 'newer') => {
			const held = msgsRef.current;
			const edge = side === 'older' ? held[0] : held.at(-1);
			if (!edge || busy.current[side]) return;
			busy.current[side] = true;
			const anchor = side === 'older' ? { before: edge.message_id } : { after: lastId(edge) };
			fetchChatWindow(scope, chatId, anchor, MEDIA_WINDOW, sig, topic, 'media').then((w) => {
				if (sig.aborted) return;
				busy.current[side] = false;
				const next = mediaMessages(msgsRef.current, w.messages);
				const moved = side === 'older' ? next[0]!.message_id !== edge.message_id : lastId(next.at(-1)!) !== lastId(edge);
				if (w.messages.length) setMsgs((c) => mediaMessages(c, w.messages));
				// A window that takes the end no further ends it there too:
				// the same cursor would only ask again.
				const more = side === 'older' ? w.has_older : w.has_newer;
				setEnds((e) => ({ ...e, [side]: more && moved }));
			}, () => { busy.current[side] = false; });
		};
		if (ends.older && i < AHEAD) load('older');
		if (ends.newer && items.length - 1 - i < AHEAD) load('newer');
	}, [ends, i, items.length, msgs, poke]);
	const go = (j: number) => {
		// A step past the end held asks again for what lies beyond, when
		// the chat may go on there (an earlier window failed).
		if (j < 0 || j > items.length - 1) setPoke((n) => n + 1);
		const to = items[Math.min(items.length - 1, Math.max(0, j))];
		if (!to || to.key === at) return;
		setAt(to.key);
		setMoved(true);
	};
	const goRef = useRef(go);
	goRef.current = go;
	const iRef = useRef(i);
	iRef.current = i;
	const closing = useRef(onClose);
	closing.current = onClose;
	const box = useRef<HTMLDivElement>(null);
	const closeBtn = useRef<HTMLButtonElement>(null);
	const strip = useRef<HTMLDivElement>(null);
	const [stage, setStage] = useState<HTMLDivElement | null>(null);
	// The photo on the stage, while shown: it zooms; a step starts fitted.
	const [img, setImg] = useState<HTMLImageElement | null>(null);
	const zoom = useZoom({ stage, img, resetKey: cur?.key });
	const zoomKey = useRef(zoom.onKey);
	zoomKey.current = zoom.onKey;
	const besideStage = useBesideClick(onClose);
	const besideBox = useBesideClick(onClose);
	useScrollLock();
	usePageZoomGuard(box);

	// Focus goes to the close button, and back to what had it on close.
	useEffect(() => {
		const before = document.activeElement as HTMLElement | null;
		closeBtn.current?.focus();
		return () => before?.focus?.({ preventScroll: true });
	}, []);
	useEffect(() => {
		const on = (e: KeyboardEvent) => {
			// Esc closes the viewer only: caught first, and stopped there.
			if (e.key === 'Escape') { e.stopImmediatePropagation(); closing.current(); return; }
			// A video's own controls keep their keys.
			if (e.target instanceof HTMLVideoElement) return;
			// + = - 0, and Shift+arrows while zoomed.
			if (zoomKey.current(e)) { e.preventDefault(); return; }
			if (e.key === 'ArrowLeft') goRef.current(iRef.current - 1);
			else if (e.key === 'ArrowRight') goRef.current(iRef.current + 1);
			else if (e.key === 'Tab') {
				// Focus stays inside the dialog.
				const all = [...(box.current?.querySelectorAll<HTMLElement>('a[href], button:not([disabled]), video[controls]') ?? [])];
				const first = all[0], last = all[all.length - 1];
				if (!first || !last) return;
				if (e.shiftKey && document.activeElement === first) last.focus();
				else if (!e.shiftKey && document.activeElement === last) first.focus();
				else return;
			} else return;
			e.preventDefault();
		};
		addEventListener('keydown', on, true);
		return () => removeEventListener('keydown', on, true);
	}, []);
	// The current thumbnail in the middle of the strip.
	useLayoutEffect(() => {
		const s = strip.current;
		const b = s?.querySelector<HTMLElement>('[aria-current="true"]');
		if (s && b) s.scrollLeft = b.offsetLeft - (s.clientWidth - b.offsetWidth) / 2;
	}, [at, items.length]);

	// A swipe steps only when fitted; a click beside the photo closes,
	// never the end of a drag or a pinch.
	const onUp = (e: PointerEvent) => {
		const d = swipeOf(zoom.onPointerUp(e), SWIPE);
		besideStage.onPointerUp(e);
		if (d > 0) go(i - 1);
		else if (d < 0) go(i + 1);
	};
	const zooming: Zooming = { style: zoom.style, onImg: setImg };
	// The strip as it was while only the zoom changes (a drag or a pinch
	// renders at every move).
	const thumbs = useMemo(() => items.length > 1 && (
		<div ref={strip} className="a-carousel-strip c-mv-strip" role="group" aria-label="Photos and videos of the chat">
			{items.map((x, j) => (
				<button key={x.key} type="button" className={x.key === at ? 'on' : ''} aria-current={x.key === at ? 'true' : undefined}
					aria-label={`${x.kind === 'photo' ? 'Photo' : 'Video'}, ${dateTime(x.msg.date, v)}`} onClick={() => goRef.current(j)}>
					<Thumb item={x} near={Math.abs(j - i) <= NEAR} clickMode={clickMode} />
				</button>
			))}
		</div>
	), [items, at, i, clickMode, v]);

	// A neighbour's picture is ready when stepped to: stored ones only,
	// and none while media load on click.
	const preload = clickMode ? [] : [items[i - 1], items[i + 1]].filter((x): x is ViewerItem => !!x && x.kind === 'photo' && x.m.stored && !!x.m.url);
	const msg = cur?.msg;
	// Its URL, also once a fetch from Telegram here or in the chat got it.
	const file = useFetched(cur?.m);
	const view = createPortal(
		<div ref={box} className="a-carousel c-mv" role="dialog" aria-modal="true" aria-label="Photos and videos" {...besideBox}>
			<div className="a-carousel-bar">
				<span className="a-grow" />
				<button type="button" className="a-carousel-btn" onClick={zoom.zoomOut} disabled={!zoom.canZoomOut} aria-label="Zoom out"><ZoomOut size={18} /></button>
				<button type="button" className="a-carousel-btn" onClick={zoom.zoomIn} disabled={!zoom.canZoomIn} aria-label="Zoom in"><ZoomIn size={18} /></button>
				{file?.url && <a className="a-carousel-btn" href={file.url} target="_blank" rel="noopener" aria-label="Open the file"><ExternalLink size={18} /></a>}
				<button ref={closeBtn} type="button" className="a-carousel-btn" onClick={onClose} aria-label="Close"><X size={20} /></button>
			</div>
			<div ref={setStage} className={`a-carousel-stage${zoom.fitted ? '' : ' zoomed'}`} onPointerDown={(e) => { zoom.onPointerDown(e); besideStage.onPointerDown(e); }} onPointerMove={zoom.onPointerMove} onPointerUp={onUp}
				onPointerCancel={(e) => { zoom.onPointerCancel(e); besideStage.onPointerCancel(e); }} onClick={besideStage.onClick}>
				{cur ? <Stage key={cur.key} item={cur} opened={cur.key === start && !moved} allowed={allowed.has(cur.key)} allow={() => setAllowed((s) => new Set(s).add(cur.key))} clickMode={clickMode} zoom={zooming} /> : <div className="a-carousel-note">No photo or video.</div>}
				{(items.length > 1 || ends.older || ends.newer) && <button type="button" className="a-carousel-nav prev" onClick={() => go(i - 1)} disabled={i === 0 && !ends.older} aria-label="Older"><ChevronLeft size={26} /></button>}
				{(items.length > 1 || ends.older || ends.newer) && <button type="button" className="a-carousel-nav next" onClick={() => go(i + 1)} disabled={i === items.length - 1 && !ends.newer} aria-label="Newer"><ChevronRight size={26} /></button>}
			</div>
			{cur && msg && (
				<div className="c-mv-info" aria-live="polite">
					<div className="c-mv-who">
						<b><Sender msg={msg} v={v} /></b>
						<span className="c-mv-date">{dateTime(msg.date, v)}</span>
						{cur.deleted && <span className="c-mv-del"><Trash2 size={12} aria-hidden="true" />{deletedTag(msg.album.length ? cur.m : msg)}</span>}
						<a className="c-mv-link" href={hrefAt(msg.message_id)} onClick={(e) => { if (plainClick(e)) { e.preventDefault(); onShowInChat(msg.message_id); } }}><MessageSquare size={13} aria-hidden="true" />Show in chat</a>
					</div>
					{msg.text && <div className="c-mv-caption"><RichText text={msg.text} entities={msg.entities} chat={chat} /></div>}
				</div>
			)}
			{thumbs}
			<div className="c-mv-preload" aria-hidden="true">{preload.map((x) => <img key={x.key} src={x.m.url!} alt="" />)}</div>
		</div>,
		document.querySelector('.app') ?? document.body,
	);
	return view;
}
