// SPDX-License-Identifier: GPL-2.0-or-later
// An MCP token's policy on the tokens page: the tools it may call
// (none ticked: every tool), whether its answers may carry file links,
// whether it sees deleted messages, whether each call has to name its
// chat, whether files that are not stored are linked too, and whether
// it is shown phone numbers
// (decisions/2026-12-21-mcp-token-policy.md,
// decisions/2026-12-22-mcp-require-group.md,
// decisions/2026-12-23-mcp-unstored-links.md,
// decisions/2026-12-23-mcp-hide-phones.md). The list's summary and
// the form's editor.
import { Pill } from '../ui/primitives.tsx';
import { Switch } from '../ui/forms.tsx';
import type { S } from '../api/schema.ts';

export type Policy = S['McpTokenPolicy'];

// A token's behaviour without a policy.
export const NO_POLICY: Policy = { tools: [], no_file_urls: false, hide_deleted: false, require_group_id: false, link_unstored_files: false, hide_phone_numbers: false };
export const isNoPolicy = (p: Policy) => !p.tools.length && !p.no_file_urls && !p.hide_deleted
	&& !p.require_group_id && !p.link_unstored_files && !p.hide_phone_numbers;
export const samePolicy = (a: Policy, b: Policy) => a.no_file_urls === b.no_file_urls && a.hide_deleted === b.hide_deleted
	&& a.require_group_id === b.require_group_id && a.link_unstored_files === b.link_unstored_files && a.hide_phone_numbers === b.hide_phone_numbers
	&& a.tools.length === b.tools.length && a.tools.every((t) => b.tools.includes(t));

export function PolicySummary({ policy }: { policy: Policy }) {
	if (isNoPolicy(policy)) return <span className="a-muted">Every tool</span>;
	return (
		<span className="a-tokscope">
			{policy.tools.length > 0 ? <span title={policy.tools.join(', ')}><Pill tone="info">{policy.tools.length === 1 ? '1 tool' : `${policy.tools.length} tools`}</Pill></span> : <Pill>Every tool</Pill>}
			{policy.no_file_urls && <Pill tone="muted">No file links</Pill>}
			{policy.hide_deleted && <Pill tone="muted">No deleted messages</Pill>}
			{policy.require_group_id && <Pill tone="muted">One chat per call</Pill>}
			{/* No effect while no_file_urls is on, which wins over it. */}
			{policy.link_unstored_files && !policy.no_file_urls && <Pill>Links to unstored files</Pill>}
			{policy.hide_phone_numbers && <Pill tone="muted">No phone numbers</Pill>}
		</span>
	);
}

// The editor: tools is kept in the order of options, the order of
// tools/list.
export function PolicyEditor({ value, onChange, options }: { value: Policy; onChange: (p: Policy) => void; options: string[] }) {
	const tick = (tool: string, on: boolean) => onChange({ ...value, tools: options.filter((t) => (t === tool ? on : value.tools.includes(t))) });
	return (
		<div className="a-field" role="group" aria-label="Policy">
			<span className="a-field-label">Tools</span>
			<div className="a-tokpolicy-tools">
				{options.map((t) => <Switch key={t} checked={value.tools.includes(t)} onChange={(on) => tick(t, on)} label={<code>{t}</code>} />)}
			</div>
			<span className="a-field-hint">{value.tools.length ? 'Any other tool does not exist for this token.' : 'None ticked: every tool.'}</span>
			<Switch checked={value.no_file_urls} onChange={(on) => onChange({ ...value, no_file_urls: on })} label="No file links: answers carry no URL of a file or photo" />
			<Switch checked={value.hide_deleted} onChange={(on) => onChange({ ...value, hide_deleted: on })} label="Hide deleted messages, with their earlier versions" />
			<Switch checked={value.require_group_id} onChange={(on) => onChange({ ...value, require_group_id: on })} label="One chat per call: a search or list of messages that names no group_id is refused" />
			{/* Disabled while no_file_urls wins over it, its value kept so
			    that turning no_file_urls off brings the choice back. */}
			<Switch checked={value.link_unstored_files} disabled={value.no_file_urls} onChange={(on) => onChange({ ...value, link_unstored_files: on })} label="Link files that are not stored: opening such a link fetches the file from Telegram" />
			{value.no_file_urls && <span className="a-field-hint">No effect while No file links is on: answers carry no file links at all.</span>}
			<Switch checked={value.hide_phone_numbers} onChange={(on) => onChange({ ...value, hide_phone_numbers: on })} label="Hide phone numbers: users are shown without them and cannot be found by them" />
		</div>
	);
}
