import { useState, useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import { notify } from '../store/notificationStore';
import { useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { errorMessage } from '../utils/errors';
import { Dialog } from './Dialog';

interface ImportModalProps {
  isOpen: boolean;
  onClose: () => void;
  onFlowImported: (flowId: string) => void;
}

interface Preview {
  format: 'go-red' | 'node-red' | 'openapi';
  name: string;
  description: string;
  flows: number;
  nodes: number;
  connections: number;
  unsupported: string[];
  /** How many endpoints an OpenAPI file has. */
  endpoints?: number;
}

/** Summarizes a Node-RED export (array of nodes with wires) for the preview. */
export function previewNodeRed(data: unknown[], knownTypes: Set<string>): Preview {
  const tabs = data.filter((item) => (item as { type?: string })?.type === 'tab') as { label?: string; info?: string }[];
  const nodes = data.filter((item) => {
    const type = (item as { type?: string })?.type;
    return type && type !== 'tab' && type !== 'group' && type !== 'subflow' && !type.startsWith('subflow:');
  }) as { type: string; wires?: unknown[][] }[];
  const unsupported = Array.from(new Set(nodes.map((n) => n.type).filter((type) => !knownTypes.has(type)))).sort();
  const connections = nodes.reduce((sum, n) => sum + (n.wires || []).reduce((s, targets) => s + (Array.isArray(targets) ? targets.length : 0), 0), 0);
  return {
    format: 'node-red',
    name: tabs.map((tab) => tab.label).filter(Boolean).join(', ') || 'Imported flow',
    description: tabs[0]?.info || '',
    flows: Math.max(tabs.length, 1),
    nodes: nodes.length,
    connections,
    unsupported,
  };
}

const FORMATS = { 'go-red': 'import.formatGoRed', 'node-red': 'import.formatNodeRed', openapi: 'import.formatOpenApi' } as const;

const METHODS = ['get', 'put', 'post', 'patch', 'delete', 'head', 'options'];

function openApiPreview(name: string, description: string, endpoints: number): Preview {
  return { format: 'openapi', name: name || 'OpenAPI', description, flows: 1, nodes: 0, connections: 0, unsupported: [], endpoints };
}

/** Summarizes an OpenAPI document. */
export function previewOpenApi(data: { info?: { title?: string; description?: string }; paths?: Record<string, object> }): Preview {
  const endpoints = Object.values(data.paths ?? {}).reduce((sum, item) => sum + METHODS.filter((method) => item && method in item).length, 0);
  return openApiPreview(data.info?.title ?? '', data.info?.description ?? '', endpoints);
}

/** The same for YAML, which only the server really reads: what the usual layout shows. */
export function previewOpenApiYaml(text: string): Preview | null {
  if (!/^["']?(openapi|swagger)["']?\s*:/m.test(text)) return null;
  const title = /^\s+title:\s*(.+?)\s*$/m.exec(text)?.[1].replace(/^(["'])(.*)\1$/, '$2') ?? '';
  const paths = /^paths:\s*$([\s\S]*?)(?=^\S|(?![\s\S]))/m.exec(text)?.[1] ?? '';
  const endpoints = paths.match(new RegExp(`^\\s+(${METHODS.join('|')}):\\s*$`, 'gm'))?.length ?? 0;
  return openApiPreview(title, '', endpoints);
}

/** A file input with a button of our own: the browser's speaks the language of the browser. */
function FilePicker({ label, file, onPick, disabled }: { label: string; file: File | null; onPick: (file: File) => void; disabled: boolean }) {
  const { t } = useTranslation();
  return (
    <div>
      <div className="text-xs font-medium text-fg mb-2">{label}</div>
      <div className="flex items-center gap-2 min-w-0">
        <label className="relative shrink-0 px-3 py-1.5 bg-sunken text-fg rounded hover:bg-line text-xs cursor-pointer focus-within:ring-2 focus-within:ring-accent">
          {t('import.choose')}
          <input
            type="file"
            accept=".json,.yaml,.yml"
            className="sr-only"
            aria-label={label}
            disabled={disabled}
            onClick={(event) => {
              event.currentTarget.value = ''; // so the same file can be chosen again after a change
            }}
            onChange={(event) => event.target.files?.[0] && onPick(event.target.files[0])}
          />
        </label>
        {file && <span className="text-xs text-muted truncate">{file.name}</span>}
      </div>
    </div>
  );
}

export function ImportModal(props: ImportModalProps) {
  return props.isOpen ? <ImportDialog {...props} /> : null;
}

function ImportDialog({ onClose, onFlowImported }: ImportModalProps) {
  const { t } = useTranslation();
  const [isImporting, setIsImporting] = useState(false);
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [preview, setPreview] = useState<Preview | null>(null);
  const [error, setError] = useState<string>('');
  const [credentialsFile, setCredentialsFile] = useState<File | null>(null);
  const [credentialSecret, setCredentialSecret] = useState('');

  const chooseFile = useCallback(
    (file: File) => {
      setSelectedFile(file);
      setPreview(null);
      setCredentialsFile(null);
      setCredentialSecret('');
      if (!/\.(json|ya?ml)$/i.test(file.name)) {
        setError(t('import.notJson'));
        return;
      }
      setError('');

      const reader = new FileReader();
      reader.onload = (loadEvent) => {
        const text = String(loadEvent.target?.result ?? '');
        try {
          const data = JSON.parse(text);
          if (Array.isArray(data)) {
            setPreview(previewNodeRed(data, new Set(useNodeTypesStore.getState().nodeTypes.map((nt) => nt.type))));
            return;
          }
          if (data && (data.openapi || data.swagger)) {
            setPreview(previewOpenApi(data));
            return;
          }
          if (!data || typeof data.name !== 'string' || !data.name) {
            setError(t('import.missingName'));
            return;
          }
          setPreview({
            format: 'go-red',
            name: data.name,
            description: data.description || '',
            flows: 1,
            nodes: data.nodes ? Object.keys(data.nodes).length : 0,
            connections: Array.isArray(data.connections) ? data.connections.length : 0,
            unsupported: [],
          });
        } catch {
          const yaml = previewOpenApiYaml(text);
          if (yaml) setPreview(yaml);
          else setError(t('import.invalidJson'));
        }
      };
      reader.readAsText(file);
    },
    [t]
  );

  const handleImport = useCallback(async () => {
    if (!selectedFile) return;
    try {
      setIsImporting(true);
      setError('');
      const importFlow = useFlowStore.getState().importFlow;
      const result =
        preview?.format === 'node-red' && credentialsFile
          ? await importFlow(selectedFile, { file: credentialsFile, secret: credentialSecret })
          : await importFlow(selectedFile);
      if (result.format === 'node-red') notify('success', t('import.successMany', { count: result.flows.length }));
      else notify('success', t('import.success', { name: result.name }));
      if (result.warnings.length > 0) {
        notify('warning', t('import.warningsToast', { count: result.warnings.length, first: result.warnings[0] }), 12000);
      }
      const kept = result.points?.kept ?? [];
      if (kept.length > 0) notify('info', t('import.pointsKept', { count: kept.length, paths: kept.join(', ') }), 12000);
      const added = result.shared?.created.length ?? 0;
      if (added > 0) notify('info', t('import.sharedCreated', { count: added }), 12000);
      onFlowImported(result.flowId);
      onClose();
    } catch (err) {
      const message = errorMessage(err);
      setError(message);
      notify('error', t('import.failed', { message }));
      setIsImporting(false);
    }
  }, [selectedFile, preview, credentialsFile, credentialSecret, onClose, onFlowImported, t]);

  return (
    <Dialog
      title={t('import.title')}
      onClose={onClose}
      size="small"
      dirty={isImporting || !!selectedFile}
      footer={
        <>
          <button className="px-3 py-1.5 text-xs text-muted hover:bg-sunken rounded" onClick={onClose} disabled={isImporting}>
            {t('import.cancel')}
          </button>
          <button
            className="px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed"
            onClick={handleImport}
            disabled={isImporting || !preview}
          >
            {isImporting ? t('import.importing') : t('import.action')}
          </button>
        </>
      }
    >
      <div className="p-4 space-y-4">
        <FilePicker label={t('import.fileLabel')} file={selectedFile} onPick={chooseFile} disabled={isImporting} />

        {preview?.format === 'node-red' && (
          <div className="space-y-2" data-testid="import-credentials">
            <FilePicker label={t('import.credentialsLabel')} file={credentialsFile} onPick={setCredentialsFile} disabled={isImporting} />
            {credentialsFile && (
              <>
                <label className="block text-xs font-medium text-fg" htmlFor="import-credential-secret">
                  {t('import.credentialSecretLabel')}
                </label>
                <input
                  id="import-credential-secret"
                  type="password"
                  autoComplete="off"
                  className="w-full px-2 py-1 text-xs bg-panel text-fg border border-line rounded"
                  value={credentialSecret}
                  onChange={(event) => setCredentialSecret(event.target.value)}
                  disabled={isImporting}
                />
                <p className="text-xs text-muted">{t('import.credentialSecretHint')}</p>
              </>
            )}
          </div>
        )}

        {error && <div className="bg-danger-soft text-danger-text p-3 rounded text-xs">{t('import.errorPrefix', { message: error })}</div>}

        {preview && (
          <div className="bg-accent-soft p-3 rounded">
            <h4 className="font-medium text-accent-text mb-2 text-xs">{t('import.preview')}</h4>
            <div className="text-xs text-fg space-y-1" data-testid="import-preview" data-format={preview.format}>
              <div>
                <strong>{t('import.format')}:</strong> {t(FORMATS[preview.format])}
              </div>
              {preview.format === 'node-red' && (
                <div>
                  <strong>{t('import.flows')}:</strong> {preview.flows}
                </div>
              )}
              <div>
                <strong>{t('import.name')}:</strong> {preview.name}
              </div>
              {preview.description && (
                <div>
                  <strong>{t('import.description')}:</strong> {preview.description}
                </div>
              )}
              {preview.endpoints !== undefined ? (
                <div>
                  <strong>{t('import.endpoints')}:</strong> {preview.endpoints}
                </div>
              ) : (
                <>
                  <div>
                    <strong>{t('import.nodes')}:</strong> {preview.nodes}
                  </div>
                  <div>
                    <strong>{t('import.connections')}:</strong> {preview.connections}
                  </div>
                </>
              )}
              {preview.unsupported.length > 0 && (
                <div className="text-warn-text" data-testid="import-unsupported">
                  <strong>{t('import.unsupported')}:</strong> {preview.unsupported.join(', ')}
                </div>
              )}
            </div>
          </div>
        )}
      </div>
    </Dialog>
  );
}
