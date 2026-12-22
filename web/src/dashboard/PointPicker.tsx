import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, CodeXml, Plus } from 'lucide-react';
import type { PointState } from '../types/generated';
import { Dialog } from './Dialog';
import { usePointTexts } from './texts';

/** Chooses points for a section. It stays open, so many tiles are as many taps. */
export function PointPicker({ points, shown, onPick, onWrite, onClose }: { points: PointState[] | null; shown: ReadonlySet<string>; onPick: (point: PointState) => void; onWrite: () => void; onClose: () => void }) {
  const { t } = useTranslation();
  const { full } = usePointTexts();
  const [search, setSearch] = useState('');
  const [added, setAdded] = useState('');
  const groups = useMemo(() => {
    const words = search.toLowerCase().split(/\s+/).filter(Boolean);
    const out = new Map<string, PointState[]>();
    for (const point of points ?? []) {
      const text = `${point.name} ${point.path}`.toLowerCase();
      if (!words.every((word) => text.includes(word))) continue;
      const group = point.path.includes('/') ? point.path.slice(0, point.path.indexOf('/')) : '';
      out.set(group, [...(out.get(group) ?? []), point]);
    }
    return [...out];
  }, [points, search]);

  return (
    <Dialog title={t('dashboard.edit.addTile')} onClose={onClose} testId="point-picker">
      <input type="search" className="db-field" aria-label={t('dashboard.edit.search')} placeholder={t('dashboard.edit.search')} value={search} onChange={(event) => setSearch(event.target.value)} />
      <p className="sr-only" aria-live="polite">
        {added}
      </p>
      <button type="button" className="db-more" onClick={onWrite} data-testid="custom-add">
        <CodeXml className="db-icon" aria-hidden="true" /> {t('dashboard.edit.custom.add')}
      </button>
      {points === null ? <p>{t('dashboard.loading')}</p> : points.length === 0 ? <p>{t('dashboard.edit.noPoints')}</p> : groups.length === 0 && <p>{t('dashboard.edit.nothingFound')}</p>}
      {groups.map(([group, members]) => (
        <section key={group} aria-label={group || undefined}>
          {group && <h3>{group}</h3>}
          <ul className="db-picks">
            {members.map((point) => {
              const there = shown.has(point.path);
              return (
                <li key={point.path}>
                  <button
                    type="button"
                    data-testid="pick"
                    data-shown={there || undefined}
                    onClick={() => {
                      onPick(point);
                      setAdded(t('dashboard.edit.added', { name: point.name }));
                    }}
                  >
                    {there ? <Check className="db-icon" aria-hidden="true" /> : <Plus className="db-icon" aria-hidden="true" />}
                    <span>
                      <b>{point.name}</b>
                      <small>
                        {point.path}
                        {there && <span className="sr-only">, {t('dashboard.edit.shown')}</span>}
                      </small>
                    </span>
                    <span className="db-pick-value">{full(point) || t('dashboard.noValue')}</span>
                  </button>
                </li>
              );
            })}
          </ul>
        </section>
      ))}
    </Dialog>
  );
}
