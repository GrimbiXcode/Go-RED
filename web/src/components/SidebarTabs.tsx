import type { ReactNode } from 'react';
import { Bug, CircleAlert, Database, Gauge, Info, Settings2 } from 'lucide-react';

/**
 * Right-hand sidebar shell with a Node-RED-style vertical icon tab strip:
 * a narrow strip of tab icons sits fixed at the far right edge, with the
 * active tab's content shown in a panel to its left. Clicking the active
 * tab's icon again collapses the panel.
 */

export interface SidebarTabDef {
  id: string;
  label: string;
  icon: ReactNode;
  content: ReactNode;
  /** Shown on the icon if it is not 0. */
  badge?: number;
}

export interface SidebarTabsProps {
  tabs: SidebarTabDef[];
  activeTabId: string | null;
  onSelectTab: (id: string | null) => void;
}

export function SidebarTabs({ tabs, activeTabId, onSelectTab }: SidebarTabsProps) {
  const activeTab = tabs.find((t) => t.id === activeTabId) || null;

  return (
    <div className="flex h-full shrink-0">
      {activeTab && (
        <div className="w-80 bg-panel border-l border-line overflow-y-auto shrink-0">
          {activeTab.content}
        </div>
      )}

      <div className="w-9 bg-sunken border-l border-line flex flex-col items-center py-2 gap-1 shrink-0">
        {tabs.map((tab) => {
          const isActive = tab.id === activeTabId;
          return (
            <button
              key={tab.id}
              className={`relative w-7 h-7 flex items-center justify-center rounded ${
                isActive ? 'bg-accent-soft text-accent-text' : 'text-muted hover:bg-surface hover:text-fg'
              }`}
              onClick={() => onSelectTab(isActive ? null : tab.id)}
              title={tab.label}
              data-testid={`sidebar-tab-${tab.id}`}
              aria-pressed={isActive}
            >
              {tab.icon}
              {!!tab.badge && (
                <span className="absolute -top-1 right-0 min-w-3.5 px-0.5 rounded-full bg-danger-soft text-danger-text text-2xs leading-3.5 font-medium" data-testid={`sidebar-badge-${tab.id}`}>
                  {tab.badge > 99 ? '99+' : tab.badge}
                </span>
              )}
            </button>
          );
        })}
      </div>
    </div>
  );
}

export function InfoTabIcon() {
  return <Info className="w-4 h-4" aria-hidden="true" />;
}

export function DebugTabIcon() {
  return <Bug className="w-4 h-4" aria-hidden="true" />;
}

export function ContextTabIcon() {
  return <Database className="w-4 h-4" aria-hidden="true" />;
}

export function ConfigTabIcon() {
  return <Settings2 className="w-4 h-4" aria-hidden="true" />;
}

export function PointsTabIcon() {
  return <Gauge className="w-4 h-4" aria-hidden="true" />;
}

export function FailedTabIcon() {
  return <CircleAlert className="w-4 h-4" aria-hidden="true" />;
}
