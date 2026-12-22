import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check } from 'lucide-react';
import { conflictPlaces, decideHunks, type Decision, type HunkPick } from '../../lib/project';
import type { ProjectConflict } from '../../types/generated';

interface HunkPickerProps {
  conflict: ProjectConflict;
  sides: { ours: string; theirs: string };
  /** The picks of a complete decision. */
  picks?: HunkPick[];
  onChange: (decision: Decision) => void;
  disabled?: boolean;
  label: string;
}

const around = 3;
const linesOf = (text = '') => text.replace(/\n$/, '').split('\n');

/** The text both agree on, shortened to the lines next to a place to choose. */
function Agreed({ text = '', first, last }: { text?: string; first: boolean; last: boolean }) {
  const lines = linesOf(text);
  const head = first ? 0 : around;
  const tail = last ? 0 : around;
  const shown = lines.length <= head + tail + 1 ? lines : [...lines.slice(0, head), null, ...(tail ? lines.slice(-tail) : [])];
  return (
    <div className="px-3 py-1 text-muted">
      {shown.map((line, index) => (
        <div key={index} className={line === null ? 'text-faint' : undefined}>
          {line === null ? '⋯' : line || ' '}
        </div>
      ))}
    </div>
  );
}

/** A merged text: where both changed the same lines, one side or both can be taken. */
export function HunkPicker({ conflict, sides, picks, onChange, disabled, label }: HunkPickerProps) {
  const { t } = useTranslation();
  const [partial, setPartial] = useState<(HunkPick | undefined)[]>([]);
  const chosen = picks ?? partial;
  const count = conflictPlaces(conflict).length;
  const hunks = conflict.hunks || [];

  const pick = (place: number, value: HunkPick) => {
    const next = Array.from({ length: count }, (_, index) => (index === place ? value : chosen[index]));
    setPartial(next);
    if (next.every((entry): entry is HunkPick => !!entry)) onChange(decideHunks(conflict, next));
  };

  let place = 0;
  return (
    <div className="border border-line rounded-md overflow-hidden text-2xs font-mono" data-testid="conflict-hunks">
      {hunks.map((hunk, index) => {
        if (!hunk.conflict) {
          return (
            <pre key={index} className="overflow-x-auto">
              <Agreed text={hunk.text} first={index === 0} last={index === hunks.length - 1} />
            </pre>
          );
        }
        const at = place++;
        const option = (value: HunkPick, name: string, text?: string) => {
          const on = chosen[at] === value;
          const taken = on || chosen[at] === 'both';
          return (
            <label
              key={value}
              className={`flex items-start gap-2 min-w-0 px-3 py-1.5 cursor-pointer focus-within:ring-2 focus-within:ring-inset focus-within:ring-accent ${
                taken ? 'bg-accent-soft/50' : 'hover:bg-surface'
              } ${chosen[at] && !taken ? 'opacity-50 hover:opacity-100' : ''}`}
              data-testid={`hunk-${value}`}
            >
              <input type="radio" className="sr-only" name={`${conflict.key} ${at}`} checked={on} onChange={() => pick(at, value)} disabled={disabled} />
              <span className="flex items-center gap-1.5 w-20 sm:w-28 shrink-0 font-sans font-medium text-muted">
                <span className={`w-4 h-4 rounded-full border flex items-center justify-center shrink-0 ${on ? 'bg-accent border-accent text-accent-fg' : 'border-line-strong'}`}>
                  {on && <Check className="w-3 h-3" aria-hidden="true" />}
                </span>
                <span className="truncate" title={name}>
                  {name}
                </span>
              </span>
              {value !== 'both' &&
                (text ? (
                  <pre className="flex-1 min-w-0 overflow-x-auto text-fg">
                    {linesOf(text).map((line, row) => (
                      <div key={row}>{line || ' '}</div>
                    ))}
                  </pre>
                ) : (
                  <span className="font-sans italic text-faint">{t('project.empty')}</span>
                ))}
            </label>
          );
        };
        return (
          <div key={index} className="border-y border-warn-text/40 divide-y divide-line first:border-t-0 last:border-b-0" role="radiogroup" aria-label={count > 1 ? `${label} ${at + 1}/${count}` : label}>
            {option('ours', sides.ours, hunk.ours)}
            {option('theirs', sides.theirs, hunk.theirs)}
            {hunk.ours && hunk.theirs && option('both', t('project.both'))}
          </div>
        );
      })}
    </div>
  );
}
