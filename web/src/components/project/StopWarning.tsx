import { useTranslation } from 'react-i18next';
import { CircleStop } from 'lucide-react';

/** Names the running flows an operation takes away. */
export function StopWarning({ names }: { names: string[] }) {
  const { t } = useTranslation();
  if (names.length === 0) return null;
  return (
    <div className="flex items-start gap-1.5 text-xs text-danger-text" role="alert" data-testid="project-stops">
      <CircleStop className="w-3.5 h-3.5 mt-px shrink-0" aria-hidden="true" />
      <span>{t('project.stops', { count: names.length, names: names.map((name) => t('project.quoted', { name })).join(', ') })}</span>
    </div>
  );
}
