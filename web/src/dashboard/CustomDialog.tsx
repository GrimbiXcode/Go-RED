import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { CustomTile, PointState } from '../types/generated';
import { Dialog } from './Dialog';

const MAX_HTML = 200 * 1024;
export const MAX_POINTS = 30;
/** What a new tile starts with, for the first point that is chosen. */
const EXAMPLE = `<p>\${name}: <b data-point="\${path}"></b></p>
<script>
  gored.onChange((points) => {
    const point = points['\${path}'];
    document.body.style.fontWeight = point && point.level !== 'normal' ? 'bold' : '';
  });
</script>`;

function exampleFor(path: string | undefined, points: PointState[]): string {
  if (path === undefined) return '';
  // A path has no characters that HTML or a string would have to escape; a name may.
  const name = (points.find((point) => point.path === path)?.name ?? path).replace(/[&<>"]/g, (c) => `&#${c.charCodeAt(0)};`);
  return EXAMPLE.split('${path}').join(path).split('${name}').join(name);
}

/** Writes a custom tile. */
export function CustomDialog({ custom, points, onSave, onClose }: { custom: CustomTile | null; points: PointState[]; onSave: (custom: CustomTile) => void; onClose: () => void }) {
  const { t } = useTranslation();
  const [name, setName] = useState(custom?.name ?? '');
  const [chosen, setChosen] = useState<string[]>(custom?.points ?? []);
  /** Null until something was written: then it is the example. */
  const [written, setWritten] = useState<string | null>(custom?.html ?? null);
  const html = written ?? exampleFor(chosen[0], points);
  const [search, setSearch] = useState('');
  const paths = useMemo(() => {
    const all = [...new Set([...chosen, ...points.map((point) => point.path)])].sort();
    const names = new Map(points.map((point) => [point.path, point.name]));
    return all.map((path) => ({ path, name: names.get(path) ?? path })).filter(({ path, name }) => chosen.includes(path) || `${name} ${path}`.toLowerCase().includes(search.trim().toLowerCase()));
  }, [chosen, points, search]);
  const tooLong = new Blob([html]).size > MAX_HTML;
  return (
    <Dialog title={t('dashboard.edit.custom.title')} onClose={onClose} testId="custom-dialog" input>
      <form
        className="db-form"
        onSubmit={(event) => {
          event.preventDefault();
          if (tooLong) return;
          onSave({ name: name.trim(), html, points: chosen });
          onClose();
        }}
      >
        <div>
          <label htmlFor="custom-name">{t('dashboard.edit.custom.name')}</label>
          <input id="custom-name" type="text" className="db-field" maxLength={120} value={name} onChange={(event) => setName(event.target.value)} />
        </div>
        <fieldset>
          <legend>{t('dashboard.edit.custom.points')}</legend>
          <input type="search" className="db-field" aria-label={t('dashboard.edit.search')} placeholder={t('dashboard.edit.search')} value={search} onChange={(event) => setSearch(event.target.value)} />
          <div className="db-checks">
            {paths.map(({ path, name: label }) => (
              <label key={path} className="db-check">
                <input
                  type="checkbox"
                  checked={chosen.includes(path)}
                  disabled={!chosen.includes(path) && chosen.length >= MAX_POINTS}
                  onChange={(event) => setChosen((old) => (event.target.checked ? [...old, path] : old.filter((other) => other !== path)))}
                />{' '}
                <span>
                  {label} <small>{path}</small>
                </span>
              </label>
            ))}
          </div>
        </fieldset>
        <div>
          <label htmlFor="custom-html">{t('dashboard.edit.custom.html')}</label>
          <textarea id="custom-html" className="db-field db-source" rows={10} spellCheck={false} value={html} onChange={(event) => setWritten(event.target.value)} />
          <small>{t('dashboard.edit.custom.hint')}</small>
          {tooLong && <p role="alert">{t('dashboard.edit.custom.tooLong')}</p>}
        </div>
        <button type="submit" className="db-button db-solid" disabled={tooLong || html.trim() === ''}>
          {t('dashboard.edit.custom.save')}
        </button>
      </form>
    </Dialog>
  );
}
