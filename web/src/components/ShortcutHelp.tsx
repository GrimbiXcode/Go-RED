import { useTranslation } from 'react-i18next';
import { Dialog } from './Dialog';

export interface ShortcutHelpProps {
  isOpen: boolean;
  onClose: () => void;
}

/** The keys are shown as they are; mouse actions are translated. */
const GROUPS: { title: string; items: [string, string][] }[] = [
  {
    title: 'shortcuts.editing',
    items: [
      ['Ctrl+Z', 'shortcuts.undo'],
      ['Ctrl+Y', 'shortcuts.redo'],
      ['Ctrl+C', 'shortcuts.copy'],
      ['Ctrl+V', 'shortcuts.paste'],
      ['Ctrl+D', 'shortcuts.duplicate'],
      ['Ctrl+A', 'shortcuts.selectAll'],
      ['Del', 'shortcuts.delete'],
      ['←↑→↓', 'shortcuts.nudge'],
      ['Shift+←↑→↓', 'shortcuts.nudgeGrid'],
    ],
  },
  {
    title: 'shortcuts.canvas',
    items: [
      ['shortcuts.keys.drag', 'shortcuts.select'],
      ['shortcuts.keys.spaceDrag', 'shortcuts.pan'],
      ['+ / −', 'shortcuts.zoom'],
      ['shortcuts.keys.doubleClick', 'shortcuts.quickAdd'],
      ['shortcuts.keys.rightClick', 'shortcuts.contextMenu'],
    ],
  },
  {
    title: 'shortcuts.flow',
    items: [
      ['Ctrl+S', 'shortcuts.deploy'],
      ['Ctrl+E', 'shortcuts.export'],
      ['Ctrl+F, /', 'shortcuts.find'],
      ['Ctrl+Shift+F', 'shortcuts.search'],
      ['?', 'shortcuts.help'],
    ],
  },
];

/** Keyboard reference, opened with "?". */
export function ShortcutHelp({ isOpen, onClose }: ShortcutHelpProps) {
  const { t } = useTranslation();
  if (!isOpen) return null;
  return (
    <Dialog title={t('shortcuts.title')} onClose={onClose} testId="shortcut-help" size="wide">
      <div className="p-4 grid grid-cols-1 sm:grid-cols-3 gap-6">
        {GROUPS.map((group) => (
          <div key={group.title}>
            <div className="text-2xs uppercase tracking-wide text-faint mb-2">{t(group.title)}</div>
            <dl className="space-y-1.5">
              {group.items.map(([keys, label]) => (
                <div key={keys} className="flex items-center gap-2 text-xs">
                  <dt>
                    <kbd className="px-1.5 py-0.5 rounded border border-line bg-surface font-mono text-2xs text-fg whitespace-nowrap">{keys.startsWith('shortcuts.') ? t(keys) : keys.replace('Ctrl', t('keys.ctrl')).replace('Del', t('keys.del'))}</kbd>
                  </dt>
                  <dd className="text-muted">{t(label)}</dd>
                </div>
              ))}
            </dl>
          </div>
        ))}
      </div>
    </Dialog>
  );
}
