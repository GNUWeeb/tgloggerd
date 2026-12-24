// SPDX-License-Identifier: GPL-2.0-or-later
// The chat's photo and video viewer, as Telegram Desktop's: a message's
// own photo or video clicked in the chat opens over the page, and the
// arrows (buttons and keys), a swipe and the strip of thumbnails below
// step through the chat's photos and videos, older to the left, newer
// to the right; albums are flattened, each item keyed by its message id.
// It opens at once from the chat's own messages. Esc, the close button,
// a click beside the media and Back close it.
//
// It fetches from Telegram only what the chat itself would: the photo
// shown, also an unstored small one, as the chat draws it, once it has
// been shown a moment (stepping past it fetches nothing); with media
// loaded on click, and for a big file, an unstored photo waits for its
// button. Videos wait for their play button, all but the one opened at;
// a neighbour's picture is preloaded only when stored, and the strip
// shows a stored photo, else a blurred preview, else an icon.
import { createContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent, type PointerEvent } from 'react';
import { createPortal } from 'react-dom';
import { ChevronLeft, ChevronRight, CloudDownload, CloudOff, ExternalLink, Image as ImageIcon, ImageOff, LoaderCircle, MessageSquare, Play, Trash2, X } from 'lucide-react';
import { useScrollLock } from '../ui/scrollLock.ts';
import { FetchButton, needsFetch, useFetched } from '../ui/fetchfile.tsx';
import { deletedTag } from '../ui/deletion.ts';
import { RichText, type RichChat } from '../ui/richtext.tsx';
import { loggerName } from '../ui/logger.ts';
import { Link } from '../nav.tsx';
import { bytes, dateTime } from '../format.ts';
import { duration } from '../ui/media.tsx';
import { NOT_AVAILABLE, usePhotoState } from '../ui/PhotoImg.tsx';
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

// The items of these messages in chat order: by message, then by the
// position in its album (an item's own id need not follow its album's).
// Deleted ones only when the chat shows them, and always the one kept.
export function flatten(msgs: readonly ChatMessage[], showDeleted: boolean, keep: number): ViewerItem[] {
	return msgs.flatMap(viewerItems).filter((x) => showDeleted || !x.deleted || x.key === keep);
}

// The media messages of a chat window, oldest first, one per id.
export function mediaMessages(msgs: readonly ChatMessage[]): ChatMessage[] {
	const by = new Map<number, ChatMessage>();
	for (const m of msgs) if (viewerItems(m).length) by.set(m.message_id, m);
	return [...by.values()].sort((a, b) => a.message_id - b.message_id);
}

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

// A photo on the stage over its blurred preview: a spinner while it
// loads, and a note if it cannot (Telegram no longer has it).
function StagePhoto({ m, alt }: { m: Media; alt: string }) {
	const src = m.url!;
	const { state, ref, onLoad, onError } = usePhotoState(src);
	const box = <div className={`a-carousel-note c-mv-missing ${m.minithumb ? 'c-blurred' : ''}`} style={blur(m)} />;
	if (state === 'failed') {
		return <div className={`a-carousel-note c-mv-missing ${m.minithumb ? 'c-blurred' : ''}`} style={blur(m)} role="img" aria-label={NOT_AVAILABLE} title={NOT_AVAILABLE}><ImageOff size={28} aria-hidden="true" /><span>{NOT_AVAILABLE}</span></div>;
	}
	return (
		<>
			<img ref={ref} className={`a-carousel-img${state === 'loading' ? ' loading' : ''}`} src={src} alt={alt} draggable={false} onLoad={onLoad} onError={onError} style={m.w && m.h ? { aspectRatio: `${m.w} / ${m.h}` } : undefined} />
			{state === 'loading' && <div className="c-mv-wait">{box}<span className="c-mv-spin" role="status" aria-label="Loading the photo"><LoaderCircle size={24} className="a-spin" /></span></div>}
		</>
	);
}

// The item on the stage. opened: the one the viewer opened at, which
// plays by itself. Any other was stepped to: a photo shows, an unstored
// one once shown a moment (allowed: shown before), or with media loaded
// on click once its button is clicked; a video waits for its play
// button.
function Stage({ item, opened, allowed, allow, clickMode }: { item: ViewerItem; opened: boolean; allowed: boolean; allow: () => void; clickMode: boolean }) {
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
		return <StagePhoto m={m} alt={label} />;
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

export function ChatMediaViewer({ seed, start, v, chat, hrefAt, onClose, onShowInChat }: ViewerProps) {
	const showDeleted = v.chat?.show_deleted !== false;
	const clickMode = v.chat?.media === 'click';
	const [msgs] = useState(() => mediaMessages(seed));
	const items = useMemo(() => flatten(msgs, showDeleted, start), [msgs, showDeleted, start]);
	const [at, setAt] = useState(start);
	// Stepped away once: the video opened at no longer plays by itself.
	const [moved, setMoved] = useState(false);
	// Unstored photos a click let load from Telegram: shown again when
	// stepped back to.
	const [allowed, setAllowed] = useState<ReadonlySet<number>>(() => new Set([start]));
	const i = Math.max(0, items.findIndex((x) => x.key === at));
	const cur = items[i];
	const go = (j: number) => {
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
	const down = useRef<number | null>(null);
	useScrollLock();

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

	const onDown = (e: PointerEvent) => { down.current = e.target instanceof HTMLVideoElement ? null : e.clientX; };
	const onUp = (e: PointerEvent) => {
		if (down.current === null) return;
		const dx = e.clientX - down.current;
		down.current = null;
		if (dx > SWIPE) go(i - 1);
		else if (dx < -SWIPE) go(i + 1);
	};
	const beside = (e: MouseEvent) => { if (e.target === e.currentTarget) onClose(); };

	// A neighbour's picture is ready when stepped to: stored ones only,
	// and none while media load on click.
	const preload = clickMode ? [] : [items[i - 1], items[i + 1]].filter((x): x is ViewerItem => !!x && x.kind === 'photo' && x.m.stored && !!x.m.url);
	const msg = cur?.msg;
	// Its URL, also once a fetch from Telegram here or in the chat got it.
	const file = useFetched(cur?.m);
	const view = createPortal(
		<div ref={box} className="a-carousel c-mv" role="dialog" aria-modal="true" aria-label="Photos and videos" onMouseDown={beside}>
			<div className="a-carousel-bar">
				<span className="a-grow" />
				{file?.url && <a className="a-carousel-btn" href={file.url} target="_blank" rel="noopener" aria-label="Open the file"><ExternalLink size={18} /></a>}
				<button ref={closeBtn} type="button" className="a-carousel-btn" onClick={onClose} aria-label="Close"><X size={20} /></button>
			</div>
			<div className="a-carousel-stage" onPointerDown={onDown} onPointerUp={onUp} onMouseDown={beside}>
				{cur ? <Stage key={cur.key} item={cur} opened={cur.key === start && !moved} allowed={allowed.has(cur.key)} allow={() => setAllowed((s) => new Set(s).add(cur.key))} clickMode={clickMode} /> : <div className="a-carousel-note">No photo or video.</div>}
				{items.length > 1 && <button type="button" className="a-carousel-nav prev" onClick={() => go(i - 1)} disabled={i === 0} aria-label="Older"><ChevronLeft size={26} /></button>}
				{items.length > 1 && <button type="button" className="a-carousel-nav next" onClick={() => go(i + 1)} disabled={i === items.length - 1} aria-label="Newer"><ChevronRight size={26} /></button>}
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
			{items.length > 1 && (
				<div ref={strip} className="a-carousel-strip c-mv-strip" role="group" aria-label="Photos and videos of the chat">
					{items.map((x, j) => (
						<button key={x.key} type="button" className={x.key === at ? 'on' : ''} aria-current={x.key === at ? 'true' : undefined}
							aria-label={`${x.kind === 'photo' ? 'Photo' : 'Video'}, ${dateTime(x.msg.date, v)}`} onClick={() => go(j)}>
							<Thumb item={x} near={Math.abs(j - i) <= NEAR} clickMode={clickMode} />
						</button>
					))}
				</div>
			)}
			<div className="c-mv-preload" aria-hidden="true">{preload.map((x) => <img key={x.key} src={x.m.url!} alt="" />)}</div>
		</div>,
		document.querySelector('.app') ?? document.body,
	);
	return view;
}
