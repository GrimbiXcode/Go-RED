import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { CustomTile, PointState } from '../types/generated';
import { Dialog } from './Dialog';

const MAX_HTML = 200 * 1024;
export const MAX_POINTS = 30;
const EXAMPLE = `<p>\${name}: <b data-point="\${path}"></b></p>
<script>
  gored.onChange((points) => {
    const point = points['\${path}'];
    document.body.style.fontWeight = point && point.level !== 'normal' ? 'bold' : '';
  });
</script>`;

/** Writes a custom tile. */
export function CustomDialog({ custom, points, onSave, onClose }: { custom: CustomTile | null; points: PointState[]; onSave: (custom: CustomTile) => void; onClose: () => void }) {
  const { t } = useTranslation();
  const [name, setName] = useState(custom?.name ?? '');
  const [html, setHtml] = useState(custom?.html ?? '');
  const [chosen, setChosen] = useState<string[]>(custom?.points ?? []);
  const [search, setSearch] = useState('');
  const paths = useMemo(() => {
    const all = [...new Set([...chosen, ...points.map((point) => point.path)])].sort();
    return all.filter((path) => chosen.includes(path) || path.toLowerCase().includes(search.trim().toLowerCase()));
  }, [chosen, points, search]);
  const tooLong = new Blob([html]).size > MAX_HTML;
  const example = () => {
    const point = points.find((candidate) => chosen.includes(candidate.path)) ?? points[0];
    if (!point) return;
    // A path has no characters that HTML or a string would have to escape; a name may.
    const escaped = point.name.replace(/[&<>"]/g, (c) => `&#${c.charCodeAt(0)};`);
    setHtml(EXAMPLE.split('${path}').join(point.path).split('${name}').join(escaped));
    setChosen((old) => (old.includes(point.path) ? old : [...old, point.path]));
  };
  return (
    <Dialog title={t('dashboard.edit.custom.title')} onClose={onClose} testId="custom-dialog">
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
            {paths.map((path) => (
              <label key={path} className="db-check">
                <input
                  type="checkbox"
                  checked={chosen.includes(path)}
                  disabled={!chosen.includes(path) && chosen.length >= MAX_POINTS}
                  onChange={(event) => setChosen((old) => (event.target.checked ? [...old, path] : old.filter((other) => other !== path)))}
                />{' '}
                {path}
              </label>
            ))}
          </div>
        </fieldset>
        <div>
          <label htmlFor="custom-html">{t('dashboard.edit.custom.html')}</label>
          <textarea id="custom-html" className="db-field db-source" rows={10} spellCheck={false} value={html} onChange={(event) => setHtml(event.target.value)} />
          <small>{t('dashboard.edit.custom.hint')}</small>
          {html === '' && points.length > 0 && (
            <button type="button" className="db-more" onClick={example}>
              {t('dashboard.edit.custom.example')}
            </button>
          )}
          {tooLong && <p role="alert">{t('dashboard.edit.custom.tooLong')}</p>}
        </div>
        <button type="submit" className="db-button db-solid" disabled={tooLong || html.trim() === ''}>
          {t('dashboard.edit.custom.save')}
        </button>
      </form>
    </Dialog>
  );
}
