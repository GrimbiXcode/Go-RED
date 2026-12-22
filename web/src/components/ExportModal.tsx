import { useCallback, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { notify } from '../store/notificationStore';
import { errorMessage } from '../utils/errors';
import { exportFlow, type ExportFormat } from '../utils/api';
import { Dialog } from './Dialog';

interface ExportModalProps {
  flowId: string;
  flowName: string;
  isOpen: boolean;
  onClose: () => void;
}

export function ExportModal(props: ExportModalProps) {
  return props.isOpen ? <ExportDialog {...props} /> : null;
}

function ExportDialog({ flowId, flowName, onClose }: ExportModalProps) {
  const { t } = useTranslation();
  const [isExporting, setIsExporting] = useState(false);
  const [format, setFormat] = useState<ExportFormat>('go-red');

  const handleExport = useCallback(async () => {
    try {
      setIsExporting(true);
      await exportFlow(flowId, format);
      notify('success', t('export.success', { name: flowName }));
      onClose();
    } catch (error) {
      notify('error', t('export.failed', { message: errorMessage(error) }));
      setIsExporting(false);
    }
  }, [flowId, flowName, format, onClose, t]);

  return (
    <Dialog
      title={t('export.title')}
      onClose={onClose}
      size="small"
      dirty={isExporting || format !== 'go-red'}
      footer={
        <>
          <button className="px-3 py-1.5 text-xs text-muted hover:bg-sunken rounded" onClick={onClose} disabled={isExporting}>
            {t('export.cancel')}
          </button>
          <button
            className="px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed"
            onClick={handleExport}
            disabled={isExporting}
          >
            {isExporting ? t('export.exporting') : t('export.action')}
          </button>
        </>
      }
    >
      <div className="p-4 space-y-4">
        <fieldset>
          <legend className="text-xs font-medium text-fg mb-2">{t('export.format')}</legend>
          <div className="space-y-1.5">
            {(['go-red', 'node-red'] as ExportFormat[]).map((option) => (
              <label key={option} className="flex items-center gap-2 text-xs text-fg cursor-pointer">
                <input type="radio" name="export-format" className="accent-accent" value={option} checked={format === option} onChange={() => setFormat(option)} />
                {option === 'go-red' ? t('export.formatGoRed') : t('export.formatNodeRed')}
              </label>
            ))}
          </div>
        </fieldset>
        <p className="text-xs text-muted">{t('export.noSecrets')}</p>
      </div>
    </Dialog>
  );
}
