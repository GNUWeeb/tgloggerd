// SPDX-License-Identifier: GPL-2.0-or-later
// A chat message's media: photos, videos, animations, stickers, voice
// notes, audio and documents, each stored, fetchable from Telegram, or
// kept as metadata only (web/docs/media.md, "Chat pages"). A media
// object has a url when its bytes are stored or fetchable; a big
// fetchable one has none until "Fetch from Telegram" (its fetch path)
// is clicked, and then the URL the fetch answered with.
import { createContext, useContext, useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { CloudDownload, CloudOff, Download, ExternalLink, Pause, Play, Trash2, X } from 'lucide-react';
import { duration } from '../ui/media.tsx';
import { useScrollLock } from '../ui/scrollLock.ts';
import { playTgs } from '../ui/lottie.ts';
import { bytes } from '../format.ts';
import { FetchButton, needsFetch, useFetched } from '../ui/fetchfile.tsx';
import { deletedTag, deletedTitle } from '../ui/deletion.ts';
import { DownloadLink, OpenLink, TextToggle, downloadHref } from '../ui/docpreview.tsx';
import type { ChatMedia, ChatMessage } from '../types.ts';

// text and pdf: a document previewed as its text, or opened in a tab.
export type MediaKind = 'photo' | 'video' | 'animation' | 'sticker' | 'voice' | 'audio' | 'document' | 'text' | 'pdf';

export type Media = ChatMedia;

const ratioOf = (m: Pick<Media, 'w' | 'h'>, def = '4 / 3') => (m.w && m.h ? `${m.w} / ${m.h}` : def);

// What a video, animation, video note or .webm sticker shows before it
// plays: its poster (the cover, else Telegram's still thumbnail) and its
// blurred preview (minithumb, inline). An older server sent only thumb,
// which held one or the other; it never names the video itself.
export function stillOf(m: Pick<Media, 'poster' | 'minithumb' | 'thumb' | 'url'>): { poster?: string; mini?: string } {
	const t = m.thumb && m.thumb !== m.url && !/\.(webm|tgs)$/i.test(m.thumb) ? m.thumb : undefined;
	const inline = !!t?.startsWith('data:');
	return { poster: m.poster ?? (inline ? undefined : t), mini: m.minithumb ?? (inline ? t : undefined) };
}

// A plain left click opens the viewer; other clicks (new tab, middle
// button) follow the link to the file itself.
export const plainClick = (e: MouseEvent) => e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey;

// The full-size viewer: a picture or a playing video over the page.
// Esc, the close button or a click beside the media closes it. It needs
// only the file's URL, name and size, so a file row can open it too.
export function Lightbox({ m, kind, onClose }: { m: Pick<Media, 'url' | 'name' | 'w' | 'h' | 'poster'>; kind: 'picture' | 'video'; onClose: () => void }) {
	const close = useRef<HTMLButtonElement>(null);
	useScrollLock();
	const closing = useRef(onClose);
	closing.current = onClose;
	useEffect(() => {
		// Esc closes the viewer only, not a dialog it was opened from
		// (a file's preview): caught first, and stopped there.
		const on = (e: KeyboardEvent) => { if (e.key === 'Escape') { e.stopImmediatePropagation(); closing.current(); } };
		addEventListener('keydown', on, true);
		close.current?.focus();
		return () => removeEventListener('keydown', on, true);
	}, []);
	const url = m.url ?? undefined;
	const box = (
		<div className="c-lightbox" role="dialog" aria-modal="true" aria-label="Media viewer" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
			<div className="c-lb-bar">
				{m.name && <span className="a-ellipsis">{m.name}</span>}
				<a className="c-lb-btn" href={url} target="_blank" rel="noopener" aria-label="Open the file"><ExternalLink size={18} /></a>
				<button ref={close} type="button" className="c-lb-btn" onClick={onClose} aria-label="Close"><X size={20} /></button>
			</div>
			{kind === 'picture'
				? <img className="c-lb-media" src={url} alt="" style={{ aspectRatio: ratioOf(m, 'auto') }} />
				: <video className="c-lb-media" src={url} poster={m.poster ?? undefined} controls autoPlay playsInline style={{ aspectRatio: ratioOf(m, 'auto') }} />}
		</div>
	);
	// Into the app root, so a transformed ancestor cannot trap the overlay.
	return createPortal(box, document.querySelector('.app') ?? document.body);
}

// What MediaOf hands the media it draws: the "Fetch from Telegram"
// button of a big unstored file (null otherwise), drawn where the media
// says it is missing, and whether this item was just fetched by a click
// here, so a video starts playing and a picture shows at once.
const FetchSlot = createContext<{ button: ReactNode; fresh: boolean }>({ button: null, fresh: false });

// What an unstored file says of itself: not stored at all, or (a big
// one with a fetch path) still on Telegram, for the button to fetch.
const notStored = (m: Media) => (m.fetch ? 'On Telegram' : 'Not stored');
const notStoredTitle = (m: Media) => (m.fetch ? 'Not stored in the archive; Fetch from Telegram gets it' : 'Not stored, only metadata kept');

function Missing({ m, ratio, label, children }: { m: Media; ratio?: string; label?: string; children?: ReactNode }) {
	const { button } = useContext(FetchSlot);
	// A blurred preview (TDLib's minithumb) shows even without the bytes;
	// it is inline, so it is preferred to a video's poster.
	const pic = m.minithumb ?? m.thumb;
	const bg = pic ? { backgroundImage: `url("${pic}")` } : {};
	return (
		<div className={`c-media c-missing ${pic ? 'c-blurred' : ''}`} style={{ ...(ratio ? { aspectRatio: ratio } : {}), ...bg }} title={notStoredTitle(m)}>
			<CloudOff size={22} /><span>{label ?? notStored(m)}</span>
			{m.size ? <span className="c-sub">{bytes(m.size)}</span> : null}
			{children}
			{button}
		</div>
	);
}

function DeletedMark({ m }: { m: Media }) {
	return m.deleted_at ? <span className="c-itemdel" title={deletedTitle(m, m.deleted_at)}><Trash2 size={11} /><span>{deletedTag(m)}</span></span> : null;
}

// A photo: the picture at its real shape; a click opens the viewer:
// onOpen's (the chat's photo viewer) when given, else the lightbox.
export function Picture({ m, single, onClick = false, onOpen }: { m: Media; single?: boolean; onClick?: boolean; onOpen?: () => void }) {
	const [asked, setShown] = useState(!onClick);
	const { fresh } = useContext(FetchSlot);
	const shown = asked || fresh;
	const [open, setOpen] = useState(false);
	const ratio = ratioOf(m);
	// Most older photos come without their size. A lone photo of unknown
	// shape takes the picture's own shape once it loads instead of a 4:3
	// box that would crop it; an album's cells keep the grid's shape.
	const natural = !!single && !(m.w && m.h);
	const cls = `c-media ${single ? 'single' : ''} ${natural ? 'natural' : ''} ${m.deleted_at ? 'deleted' : ''}`;
	if (!m.url) return <Missing m={m} ratio={ratio} />;
	// "Load media on click": a placeholder until asked for.
	if (!shown) return <button type="button" className={`${cls} c-missing c-reveal`} style={{ aspectRatio: ratio }} onClick={() => setShown(true)}><Download size={20} /><span>Show</span></button>;
	return (
		<>
			<a className={cls} style={natural ? undefined : { aspectRatio: ratio }} href={m.url} target="_blank" rel="noopener" aria-label="Photo"
				onClick={(e) => { if (plainClick(e)) { e.preventDefault(); if (onOpen) onOpen(); else setOpen(true); } }}>
				<img src={m.thumb ?? m.url} alt="" loading="lazy" decoding="async" />
				<DeletedMark m={m} />
			</a>
			{open && <Lightbox m={m} kind="picture" onClose={() => setOpen(false)} />}
		</>
	);
}

// The blurred preview under a video's poster or first frame, while it
// loads, and alone when there is neither.
const Mini = ({ src }: { src?: string }) => (src ? <img className="c-mini" src={src} alt="" aria-hidden="true" /> : null);

// A video, or an animation when the viewer must ask for it: a still box
// that fetches nothing of the video until clicked, then plays in the
// viewer. It shows the video's poster; without one, a stored video shows
// its first frame unless media load on click. Loading on click fetches
// no poster either: only the inline blurred preview shows.
export function VideoBox({ m, single, animation = false, onClick = false, onOpen }: { m: Media; single?: boolean; animation?: boolean; onClick?: boolean; onOpen?: () => void }) {
	const [open, setShown] = useState(false);
	// The chat's photo viewer, when given, plays it instead of the lightbox.
	const opening = useRef(onOpen);
	opening.current = onOpen;
	const setOpen = (x: boolean) => { if (x && opening.current) opening.current(); else setShown(x); };
	// Fetched by a click just now: it plays (a partial file streams as
	// it arrives).
	const { fresh } = useContext(FetchSlot);
	useEffect(() => { if (fresh) setOpen(true); }, [fresh]);
	// A video note is round, as Telegram shows it.
	const ratio = m.round ? '1 / 1' : ratioOf(m, '16 / 9');
	const cls = `c-media c-videowrap ${single ? 'single' : ''} ${m.round ? 'round' : ''} ${m.deleted_at ? 'deleted' : ''}`;
	const info = <span className="c-dur">{animation ? 'GIF' : m.duration ? duration(m.duration) : ''}{m.size ? `${animation || m.duration ? ' . ' : ''}${bytes(m.size)}` : ''}</span>;
	if (!m.url) return <Missing m={m} ratio={ratio}>{m.duration ? <span className="c-sub">{duration(m.duration)}</span> : null}</Missing>;
	const still = stillOf(m);
	const poster = onClick ? undefined : still.poster;
	const lazy = !m.stored || onClick || !!poster;
	return (
		<>
			<a className={cls} style={{ aspectRatio: ratio }} href={m.url} target="_blank" rel="noopener" aria-label={animation ? 'Animation' : 'Video'}
				onClick={(e) => { if (plainClick(e)) { e.preventDefault(); setOpen(true); } }}>
				<Mini src={still.mini} />
				<video src={lazy ? undefined : m.url} poster={poster} preload={lazy ? 'none' : 'metadata'} muted playsInline tabIndex={-1} />
				<span className="c-playbig">{m.stored ? <Play size={22} fill="currentColor" /> : <CloudDownload size={22} />}</span>
				{!m.stored && <span className="c-fetch">Load from Telegram</span>}
				{info}
				<DeletedMark m={m} />
			</a>
			{open && <Lightbox m={{ ...m, poster }} kind="video" onClose={() => setOpen(false)} />}
		</>
	);
}

// An animation (GIF as mp4): plays inline, muted and looping, once its
// bytes may load; otherwise the click-to-play box.
export function Animation({ m, onClick = false }: { m: Media; onClick?: boolean }) {
	const [open, setOpen] = useState(false);
	if (!m.url || !m.stored || onClick) return <VideoBox m={m} single animation onClick={onClick} />;
	const { poster, mini } = stillOf(m);
	return (
		<>
			<a className="c-media single c-videowrap" style={{ aspectRatio: ratioOf(m, '1 / 1') }} href={m.url} target="_blank" rel="noopener" aria-label="Animation"
				onClick={(e) => { if (plainClick(e)) { e.preventDefault(); setOpen(true); } }}>
				<Mini src={mini} />
				<video src={m.url} poster={poster} autoPlay loop muted playsInline tabIndex={-1} />
				<span className="c-dur">GIF</span>
			</a>
			{open && <Lightbox m={m} kind="video" onClose={() => setOpen(false)} />}
		</>
	);
}

// A sticker's format: Go's, else from how it renders or its extension.
export const stickerFormat = (m: Media) => m.format ?? (m.render === 'lottie' || m.ext === 'tgs' ? 'tgs' : m.render === 'animation' || m.ext === 'webm' ? 'webm' : 'webp');

// An animated (.tgs) sticker: its emoji until the Lottie player draws
// it, and if it cannot.
function LottieSticker({ m }: { m: Media }) {
	const box = useRef<HTMLDivElement>(null);
	const [state, setState] = useState<'wait' | 'ready' | 'failed'>('wait');
	useEffect(() => {
		if (!box.current || !m.url) return;
		setState('wait');
		return playTgs(box.current, m.url, () => setState('ready'), () => setState('failed'));
	}, [m.url]);
	const label = `sticker ${m.emoji ?? ''}`.trim();
	return (
		<div className={`c-sticker c-lottie ${state}`} role="img" aria-label={label} title={state === 'failed' ? 'This animated sticker could not be played' : undefined}>
			<div ref={box} className="c-lottie-box" aria-hidden="true" />
			{state !== 'ready' && <span className="c-sticker-emoji c-lottie-emoji" aria-hidden="true">{m.emoji || '?'}</span>}
		</div>
	);
}

// A sticker: an image, a looping video, or a Lottie animation; one with
// a fetch path but no url offers "Fetch from Telegram" (a gift's or a
// giveaway's sticker too).
export function Sticker({ m }: { m: Media }) {
	return <MediaOf m={m} kind="sticker" onClick={false} />;
}

function StickerAs({ m }: { m: Media }) {
	const [open, setOpen] = useState(false);
	const { button } = useContext(FetchSlot);
	const f = stickerFormat(m);
	const poster = f === 'webm' ? stillOf(m).poster : undefined;
	if (m.url && f === 'tgs') return <LottieSticker m={m} />;
	// An unstored video sticker still shows its still picture.
	if (!m.url && poster) return <><img className="c-sticker" src={poster} alt={`sticker ${m.emoji ?? ''}`.trim()} title={notStored(m)} loading="lazy" />{button}</>;
	if (!m.url) return <><div className="c-sticker c-sticker-emoji" role="img" aria-label={`sticker ${m.emoji ?? ''}`.trim()} title={notStored(m)}>{m.emoji || <CloudOff size={40} />}</div>{button}</>;
	if (f === 'tgs') return <div className="c-sticker c-sticker-emoji" role="img" aria-label={`sticker ${m.emoji ?? ''}`.trim()}>{m.emoji || <CloudOff size={40} />}</div>;
	if (f === 'webm') return <video className="c-sticker" src={m.url} poster={poster} autoPlay loop muted playsInline aria-label={`sticker ${m.emoji ?? ''}`.trim()} />;
	return (
		<>
			<button type="button" className="c-sticker c-sticker-btn" onClick={() => setOpen(true)} aria-label={`sticker ${m.emoji ?? ''}`.trim()}>
				<img src={m.thumb ?? m.url} alt={m.emoji ?? ''} loading="lazy" />
			</button>
			{open && <Lightbox m={m} kind="picture" onClose={() => setOpen(false)} />}
		</>
	);
}

// A voice note: a play button over its waveform; the bars fill as it
// plays. Nothing is fetched before the first play.
export function Voice({ m }: { m: Media }) {
	const audio = useRef<HTMLAudioElement>(null);
	const { button } = useContext(FetchSlot);
	const [playing, setPlaying] = useState(false);
	const [at, setAt] = useState(0);
	const total = m.duration ?? 0;
	const wave = m.wave ?? [];
	const done = total > 0 ? at / total : 0;
	const toggle = () => {
		const a = audio.current;
		if (!a) return;
		if (a.paused) void a.play().catch(() => setPlaying(false));
		else a.pause();
	};
	return (
		<div className="c-voice">
			<button type="button" className="c-play" aria-label={playing ? 'Pause' : 'Play'} disabled={!m.url} onClick={toggle}>
				{playing ? <Pause size={16} fill="currentColor" /> : m.url ? <Play size={16} fill="currentColor" /> : <CloudOff size={16} />}
			</button>
			<div>
				<div className="c-wave" aria-hidden="true">{wave.map((w, i) => <span key={i} className={(i + 0.5) / wave.length <= done ? 'on' : ''} style={{ height: 4 + (w / 31) * 18 }} />)}</div>
				<span className="c-sub">{playing || at > 0 ? `${duration(Math.floor(at))} / ` : ''}{duration(total)}{!m.stored && (m.url ? ' . from Telegram' : m.fetch ? ' . on Telegram' : ' . not stored')}</span>
				{button}
			</div>
			{m.url && (
				<audio ref={audio} src={m.url} preload="none"
					onPlay={() => setPlaying(true)} onPause={() => setPlaying(false)}
					onEnded={() => { setPlaying(false); setAt(0); }}
					onTimeUpdate={(e) => setAt(e.currentTarget.currentTime)} />
			)}
		</div>
	);
}

// A document, or an audio file (with a player): a link with its name
// and size that downloads it; an unstored one that may be fetched
// downloads from Telegram. A text document shows its text on demand, a
// PDF opens in a new tab.
export function DocFile({ m, audio = false, preview }: { m: Media; audio?: boolean; preview?: 'text' | 'pdf' }) {
	// Music shows as its performer and title when the file says them.
	const tag = audio && (m.title || m.performer) ? [m.performer, m.title].filter(Boolean).join(' - ') : '';
	const label = tag || m.name;
	const { button } = useContext(FetchSlot);
	const sub = <span className="c-sub">{bytes(m.size ?? 0)}{audio && m.duration ? ` . ${duration(m.duration)}` : ''}{!m.stored && (m.url ? ' . load from Telegram' : m.fetch ? ' . on Telegram' : ' . not stored')}</span>;
	return (
		<div className={`c-docwrap ${m.deleted_at ? 'deleted' : ''}`}>
			{m.url
				? <a className="c-doc" href={downloadHref(m.url)} download={m.name || undefined}>
					<span className="c-docicon">{m.stored ? <Download size={18} /> : <CloudDownload size={18} />}</span>
					<span className="c-docmeta"><b>{label}</b>{tag && m.name ? <span className="c-sub">{m.name}</span> : null}{sub}</span>
				</a>
				: <div className="c-doc" title={notStoredTitle(m)}>
					<span className="c-docicon off"><CloudOff size={18} /></span>
					<span className="c-docmeta"><b>{label}</b>{tag && m.name ? <span className="c-sub">{m.name}</span> : null}{sub}</span>
				</div>}
			{button}
			{audio && m.url && <audio className="c-audio" src={m.url} controls preload="none" aria-label={label ? `Play ${label}` : 'Play'} />}
			{preview && m.url && <div className="c-docacts">{preview === 'pdf' ? <OpenLink url={m.url} /> : <TextToggle url={m.url} name={m.name} />}</div>}
			<DeletedMark m={m} />
		</div>
	);
}

// One media object as its kind, with "Fetch from Telegram" where it
// has a fetch path but no url. doc: a document drawn as a picture or a
// video, which keeps its download beside it.
export function MediaOf({ m: given, kind, single, onClick, doc = false, onOpen }: { m: Media; kind: MediaKind; single?: boolean; onClick: boolean; doc?: boolean; onOpen?: () => void }) {
	const m = useFetched(given);
	const [fresh, setFresh] = useState(false);
	const button = needsFetch(m) ? <FetchButton path={m.fetch!} small onDone={() => setFresh(true)} /> : null;
	const drawn = <MediaAs m={m} kind={kind} single={single} onClick={onClick} onOpen={onOpen} />;
	return (
		<FetchSlot.Provider value={{ button, fresh }}>
			{doc && m.url && tile(kind) ? <div className="c-docprev">{drawn}<div className="c-docacts"><DownloadLink url={m.url} name={m.name} /></div></div> : drawn}
		</FetchSlot.Provider>
	);
}

function MediaAs({ m, kind, single, onClick, onOpen }: { m: Media; kind: MediaKind; single?: boolean; onClick: boolean; onOpen?: () => void }) {
	switch (kind) {
		case 'photo': return <Picture m={m} single={single} onClick={onClick} onOpen={onOpen} />;
		case 'video': return <VideoBox m={m} single={single} onClick={onClick} onOpen={onOpen} />;
		case 'animation': return single ? <Animation m={m} onClick={onClick} /> : <VideoBox m={m} animation onClick={onClick} />;
		case 'sticker': return <StickerAs m={m} />;
		case 'voice': return <Voice m={m} />;
		case 'audio': return <DocFile m={m} audio />;
		case 'text': return <DocFile m={m} preview="text" />;
		case 'pdf': return <DocFile m={m} preview="pdf" />;
		default: return <DocFile m={m} />;
	}
}

const KINDS: readonly string[] = ['photo', 'video', 'animation', 'sticker', 'voice', 'audio', 'document'];
const tile = (k: MediaKind) => k === 'photo' || k === 'video' || k === 'animation';

// How a media object draws: by the content type, which keeps stickers
// and voice notes their own look, corrected by Go's render where it
// says more (a "document" that is really a picture or a video). A video
// note is a video (drawn round) even without a render.
export function kindOf(ct: string, m: Media): MediaKind | null {
	const k = ct === 'video_note' ? 'video' : KINDS.includes(ct) ? (ct as MediaKind) : null;
	if (k === 'sticker' || k === 'voice') return k;
	switch (m.render) {
		case 'image': return 'photo';
		case 'video': return 'video';
		case 'animation': return 'animation';
		case 'lottie': return 'sticker';
		case 'audio': return 'audio';
		case 'text': return 'text';
		case 'pdf': return 'pdf';
		case 'file': return 'document';
		default: return k;
	}
}

// One of the photos and videos the chat's viewer steps through: an
// item of a message, keyed by its own message id.
export type ViewerItem = { key: number; msg: ChatMessage; m: Media; kind: 'photo' | 'video'; deleted: string | null };

// A message's own photos and videos, as the chat's only=media window
// holds them: the items whose own content type is a photo or a video
// and that draw as one (not a GIF, a video note, or a document that is
// a picture). An album's items each say their message id and deletion;
// a lone item is its message.
export function viewerItems(msg: ChatMessage): ViewerItem[] {
	if (!msg.media) return [];
	const album = msg.album.length > 0;
	const out: ViewerItem[] = [];
	[msg.media, ...msg.album].forEach((m, i) => {
		const own = m.kind ?? msg.content_type;
		const key = i === 0 ? m.message_id ?? msg.message_id : m.message_id;
		if ((own !== 'photo' && own !== 'video') || kindOf(own, m) !== own || key === undefined) return;
		// An album is deleted only when all its items are; each item says
		// its own.
		const deleted = album ? m.deleted_at ?? (i === 0 ? msg.deleted_at : null) : msg.deleted_at;
		out.push({ key, msg, m, kind: own, deleted });
	});
	return out;
}

// A message's media and album: one item as itself; an album of photos
// and videos as a grid, any other items (documents, audio) one below
// the other. Each item has its own kind and deletion. It needs only the
// content type, media and album, so the message page uses it too.
// open: the chat's photo viewer, at an item's key, for the photos and
// videos it steps through (viewerItems); other items, and every item
// without it, open the lightbox.
export function MessageMedia({ msg, onClick, open }: { msg: Pick<ChatMessage, 'content_type' | 'media' | 'album'>; onClick: boolean; open?: { msg: ChatMessage; at: (key: number) => void } }) {
	const ct = msg.content_type;
	// A video note is round, whether or not its media says so.
	const media = msg.media && ct === 'video_note' && !msg.media.round ? { ...msg.media, round: true } : msg.media;
	const base = media ? kindOf(ct, media) : null;
	if (!media || !base) return null;
	const viewed = new Map(open ? viewerItems(open.msg).map((x) => [x.m, x.key]) : []);
	const items = [msg.media!, ...msg.album].map((m, i) => {
		const key = viewed.get(m);
		return { m: i === 0 ? media : m, kind: (m.kind ? kindOf(m.kind, m) : null) ?? base, onOpen: key === undefined ? undefined : () => open!.at(key) };
	});
	// A lone document drawn as a picture or a video keeps its download.
	if (items.length === 1) return <MediaOf m={media} kind={base} single onClick={onClick} doc={ct === 'document'} onOpen={items[0]!.onOpen} />;
	const grid = items.filter((x) => tile(x.kind));
	const rest = items.filter((x) => !tile(x.kind));
	return (
		<div className="c-albumwrap" aria-label={`album . ${items.length} items`}>
			{grid.length > 0 && (
				<div className={`c-album n${Math.min(4, grid.length)}`}>
					{grid.map((x, i) => <MediaOf key={i} m={x.m} kind={x.kind} onClick={onClick} onOpen={x.onOpen} />)}
				</div>
			)}
			{rest.map((x, i) => <MediaOf key={i} m={x.m} kind={x.kind} onClick={onClick} onOpen={x.onOpen} />)}
		</div>
	);
}
