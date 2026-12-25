// SPDX-License-Identifier: GPL-2.0-or-later
// A carousel's strip of thumbnails keeps the current one (the button
// with aria-current="true") in its middle, on open and after each step,
// so a strip that overflows shows where the viewer is. Measured on the
// page, so it holds whatever the strip's offset parent is.
import { useLayoutEffect, type RefObject } from 'react';

export function useStripFollow(strip: RefObject<HTMLElement | null>, key: unknown) {
	useLayoutEffect(() => {
		const s = strip.current;
		const b = s?.querySelector<HTMLElement>('[aria-current="true"]');
		if (!s || !b) return;
		const sr = s.getBoundingClientRect(), br = b.getBoundingClientRect();
		s.scrollLeft += br.left - sr.left - (s.clientWidth - br.width) / 2;
	}, [strip, key]);
}
