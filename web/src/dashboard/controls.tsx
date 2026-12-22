import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { PointControl, PointState } from '../types/generated';
import { triggers } from './condition';
import { Dialog } from './Dialog';
import { FormFields } from './FormFields';
import { operate, useLiveStore, type Refusal } from './live';
import { usePointTexts, Value } from './texts';

/**
 * Operating a point (docs/PROTOCOL.md, "Commands"). A control never
 * claims what is not confirmed: after a tap it shows that it waits, and only
 * the value the device reports moves it. What waits and what failed comes
 * from the server and is the same on every open page.
 */

type PointValue = PointState['value'];

/** How long the second tap of a guard may take. */
export const ASK_MS = 4000;
/** How long to press a control that wants to be held. */
export const HOLD_MS = 1000;
/** How long the dashboard says that a command was not confirmed. */
const UNCONFIRMED_MS = 20_000;
const REFUSAL_MS = 6000;
/** Arrow keys change a slider step by step; only where it comes to rest is sent. */
export const KEY_REST_MS = 600;

const timeoutOf = (point: PointState) => (point.command?.timeout || 5) * 1000;
const isPending = (point: PointState) => point.command?.status === 'pending';

export interface Operation {
  /** Sends a command; nothing happens while one is on its way to the server. Null when the server took it. */
  send: (value: PointValue) => Promise<Refusal | null>;
  /** The value on its way to the server. */
  sending: { value: PointValue } | null;
  refusal: Refusal | null;
}

/** Sends the commands of one tile. */
export function useOperation(path: string): Operation {
  const [sending, setSending] = useState<Operation['sending']>(null);
  const [refusal, setRefusal] = useState<Refusal | null>(null);
  const busy = useRef(false);
  const send = useCallback(
    async (value: PointValue): Promise<Refusal | null> => {
      const { status, points } = useLiveStore.getState();
      // By the store, not by what was drawn: two quick taps see the same picture.
      const point = points[path];
      if (busy.current || status !== 'live' || !point?.listening) return 'notTaken';
      if (isPending(point) && point.command?.value === value) return 'notTaken';
      busy.current = true;
      setSending({ value });
      setRefusal(null);
      const result = await operate(path, value);
      busy.current = false;
      setSending(null);
      setRefusal(result);
      return result;
    },
    [path]
  );
  useEffect(() => {
    if (!refusal) return;
    const timer = setTimeout(() => setRefusal(null), REFUSAL_MS);
    return () => clearTimeout(timer);
  }, [refusal]);
  return { send, sending, refusal };
}

/** The value that is asked for but not confirmed; undefined when there is none. */
const wanted = (point: PointState, operation: Operation): PointValue | undefined => (operation.sending ? operation.sending.value : isPending(point) ? point.command?.value : undefined);

/** What there is to say about operating the point. */
export function useOperationNote(point: PointState, operation: Operation, now: number, online: boolean, locked = false): string {
  const { t } = useTranslation();
  const { control } = point.definition;
  if (!control || !online) return '';
  if (locked) return t('dashboard.viewOnly');
  if (operation.refusal) return t(`dashboard.refused.${operation.refusal}`);
  // A switch says itself that it is switching.
  if (wanted(point, operation) !== undefined) return control.kind === 'switch' ? '' : t('dashboard.waits');
  const { command } = point;
  if (command) {
    const since = now - Date.parse(command.at);
    if (command.status === 'unconfirmed' && since < timeoutOf(point) + UNCONFIRMED_MS) return t('dashboard.unconfirmed');
    if (command.status === 'sent' && triggers(control) && since < REFUSAL_MS) return t('dashboard.sent');
  }
  // A stopped source is stated already.
  if (!point.listening) return point.active ? t('dashboard.notListening') : '';
  // The value shown is then only what was asked for. A button shows none.
  return control.noFeedback && !triggers(control) ? t('dashboard.noFeedback') : '';
}

/** Runs out while the device has time to confirm. */
export function PendingBar({ point, now }: { point: PointState; now: number }) {
  // Fixed at the start: a changed delay would make the animation jump.
  const [elapsed] = useState(() => Math.max(0, now - Date.parse(point.command!.at)));
  return <span className="db-wait" aria-hidden="true" data-testid="tile-pending" style={{ animationDuration: `${timeoutOf(point)}ms`, animationDelay: `${-elapsed}ms` }} />;
}

/** A question that takes itself back when it is not answered. */
export function useAsk<T>() {
  const [asked, setAsked] = useState<{ value: T } | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout>>();
  const keep = useCallback(() => clearTimeout(timer.current), []);
  const drop = useCallback(() => {
    clearTimeout(timer.current);
    setAsked(null);
  }, []);
  const later = useCallback(() => {
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setAsked(null), ASK_MS);
  }, []);
  const ask = useCallback(
    (value: T) => {
      setAsked({ value });
      later();
    },
    [later]
  );
  useEffect(() => keep, [keep]);
  return { asked, ask, drop, keep, later };
}

interface PressProps {
  /** What it does, for the question. */
  what: string;
  onDone: () => void;
  disabled: boolean;
  /** Not now, but the button keeps its focus. */
  blocked?: boolean;
  children: ReactNode;
}

/** Acts after a second tap. */
function ConfirmButton({ what, onDone, disabled, blocked, children }: PressProps) {
  const { t } = useTranslation();
  const { asked, ask, drop } = useAsk<true>();
  return (
    <button
      type="button"
      className="db-button db-press"
      disabled={disabled}
      aria-disabled={blocked || undefined}
      onClick={() => {
        if (blocked) return;
        if (!asked) return ask(true);
        drop();
        onDone();
      }}
    >
      {asked ? t('dashboard.really', { value: what }) : children}
    </button>
  );
}

/** Acts when it was held for a second; with the keyboard, when it is pressed twice. */
function HoldButton({ what, onDone, disabled, blocked, children, onHold, onRelease }: PressProps & { onHold?: () => void; onRelease?: () => void }) {
  const { t } = useTranslation();
  const { asked, ask, drop } = useAsk<true>();
  const [held, setHeld] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>();
  const latest = useRef(onDone);
  latest.current = onDone;
  const idle = disabled || !!blocked;
  const stop = () => {
    if (!held) return;
    clearTimeout(timer.current);
    setHeld(false);
    onRelease?.();
  };
  // A control that is locked while a finger rests on it must not fire.
  useEffect(() => {
    if (idle) {
      clearTimeout(timer.current);
      setHeld(false);
    }
  }, [idle]);
  useEffect(() => () => clearTimeout(timer.current), []);
  return (
    <button
      type="button"
      className="db-button db-press db-hold"
      data-held={held || undefined}
      disabled={disabled}
      aria-disabled={blocked || undefined}
      onPointerDown={(event) => {
        if (idle || event.button > 0) return;
        setHeld(true);
        onHold?.();
        clearTimeout(timer.current);
        timer.current = setTimeout(() => {
          setHeld(false);
          latest.current();
        }, HOLD_MS);
      }}
      onPointerUp={stop}
      onPointerLeave={stop}
      onPointerCancel={stop}
      onContextMenu={(event) => event.preventDefault()}
      onClick={(event) => {
        // A click without a pointer: keyboard or assistive technology.
        if (event.detail > 0 || idle) return;
        if (!asked) return ask(true);
        drop();
        onDone();
      }}
    >
      <span>{asked ? t('dashboard.really', { value: what }) : children}</span>
    </button>
  );
}

interface ControlProps {
  point: PointState;
  control: PointControl;
  operation: Operation;
  disabled: boolean;
}

function Switch({ point, control, operation, disabled }: ControlProps) {
  const { t } = useTranslation();
  const { value } = usePointTexts();
  const { asked, ask, drop } = useAsk<boolean>();
  const pending = wanted(point, operation) !== undefined;
  const next = point.value !== true;
  const actual = value(point) ?? t('dashboard.unknownValue');
  if (control.guard === 'hold') {
    return (
      <>
        <Value point={point} none={t('dashboard.unknownValue')} />
        <HoldButton what={value(point, next) ?? ''} disabled={disabled} blocked={pending} onDone={() => void operation.send(next)}>
          {pending ? t('dashboard.switching') : t('dashboard.holdFor', { value: value(point, next) })}
        </HoldButton>
      </>
    );
  }
  return (
    <button
      type="button"
      role="switch"
      className="db-switch"
      aria-label={point.name}
      aria-checked={pending || typeof point.value !== 'boolean' ? 'mixed' : point.value}
      aria-disabled={pending || undefined}
      data-wait={pending || undefined}
      disabled={disabled}
      onClick={() => {
        if (pending) return;
        if (control.guard === 'confirm' && asked?.value !== next) return ask(next);
        drop();
        void operation.send(next);
      }}
    >
      <i aria-hidden="true" />
      <span aria-live="polite">{pending ? t('dashboard.switching') : asked ? t('dashboard.really', { value: value(point, asked.value) }) : actual}</span>
    </button>
  );
}

function Trigger({ point, control, operation, disabled }: ControlProps) {
  const { t } = useTranslation();
  const pending = wanted(point, operation) !== undefined;
  const label = control.label || t('dashboard.trigger');
  const press = () => void operation.send(true);
  const Press = control.guard === 'hold' ? HoldButton : ConfirmButton;
  return (
    <>
      {point.value !== null && point.value !== undefined && !control.noFeedback && <Value point={point} />}
      {control.guard ? (
        <Press what={label} disabled={disabled} blocked={pending} onDone={press}>
          {control.guard === 'hold' ? t('dashboard.holdFor', { value: label }) : label}
        </Press>
      ) : (
        <button type="button" className="db-button db-press" disabled={disabled} aria-disabled={pending || undefined} onClick={() => !pending && press()}>
          {label}
        </button>
      )}
    </>
  );
}

/** Asks before a chosen value is sent, the way the guard wants it. */
function Question({ point, control, value, onYes, ask }: { point: PointState; control: PointControl; value: PointValue; onYes: () => void; ask: { drop: () => void; keep: () => void; later: () => void } }) {
  const { t } = useTranslation();
  const { full } = usePointTexts();
  const text = full(point, value);
  return (
    <span className="db-question">
      {control.guard === 'hold' ? (
        <HoldButton what={text} disabled={false} onDone={onYes} onHold={ask.keep} onRelease={ask.later}>
          {t('dashboard.holdFor', { value: text })}
        </HoldButton>
      ) : (
        <button type="button" className="db-button db-press" onClick={onYes}>
          {t('dashboard.really', { value: text })}
        </button>
      )}
      <button type="button" className="db-button db-quiet" onClick={ask.drop}>
        {t('dashboard.cancel')}
      </button>
    </span>
  );
}

function Slider({ point, control, operation, disabled }: ControlProps) {
  const { t } = useTranslation();
  const { full } = usePointTexts();
  const question = useAsk<number>();
  const input = useRef<HTMLInputElement>(null);
  /** Where the user holds the slider; values that arrive do not move it then. */
  const [draft, setDraft] = useState<number | null>(null);
  const gesture = useRef<'pointer' | 'key' | 'cancelled'>('pointer');
  const timer = useRef<ReturnType<typeof setTimeout>>();

  const commit = (value: number) => {
    setDraft(null);
    if (control.guard) question.ask(value);
    else void operation.send(value);
  };
  const latest = useRef(commit);
  latest.current = commit;
  // React's onChange is the input event. The DOM's change event comes when
  // the slider is let go, which is when a command may leave.
  useEffect(() => {
    const element = input.current!;
    const onChange = () => {
      clearTimeout(timer.current);
      if (gesture.current === 'cancelled') return setDraft(null);
      const value = Number(element.value);
      if (gesture.current === 'key') timer.current = setTimeout(() => latest.current(value), KEY_REST_MS);
      else latest.current(value);
    };
    element.addEventListener('change', onChange);
    return () => {
      clearTimeout(timer.current);
      element.removeEventListener('change', onChange);
    };
  }, []);
  // Let go where it started: there is no change event.
  const letGo = () => {
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setDraft(null), 100);
  };

  const shown = draft ?? question.asked?.value ?? wanted(point, operation) ?? point.value;
  const known = typeof shown === 'number';
  return (
    <>
      <Value point={point} of={known ? shown : null} small none={t('dashboard.unknownValue')} />
      <input
        ref={input}
        type="range"
        className="db-slider"
        aria-label={point.name}
        aria-valuetext={known ? full(point, shown) : t('dashboard.unknownValue')}
        min={control.min ?? 0}
        max={control.max ?? 0}
        step={control.step || 1}
        value={known ? shown : (control.min ?? 0)}
        disabled={disabled}
        onPointerDown={() => {
          gesture.current = 'pointer';
          question.drop();
        }}
        onPointerCancel={() => {
          // The finger scrolls the page.
          gesture.current = 'cancelled';
          letGo();
        }}
        onPointerUp={letGo}
        onKeyDown={() => (gesture.current = 'key')}
        onChange={(event) => setDraft(Number(event.target.value))}
      />
      {question.asked && draft === null && !disabled && (
        <Question
          point={point}
          control={control}
          value={question.asked.value}
          ask={question}
          onYes={() => {
            void operation.send(question.asked!.value);
            question.drop();
          }}
        />
      )}
    </>
  );
}

function Select({ point, control, operation, disabled }: ControlProps) {
  const { t } = useTranslation();
  const question = useAsk<string>();
  const options = control.options ?? [];
  const want = wanted(point, operation);
  const choose = (value: string) => (control.guard ? question.ask(value) : void operation.send(value));
  const labels = options.map((o) => o.label || o.value);
  const segments = options.length <= 4 && labels.every((label) => label.length <= 14);
  const fits = options.some((o) => o.value === point.value);
  return (
    <>
      {!fits && <Value point={point} none={t('dashboard.unknownValue')} />}
      {segments ? (
        <span role="group" aria-label={point.name} className="db-segments">
          {options.map((o, i) => (
            <button
              key={o.value}
              type="button"
              aria-pressed={o.value === point.value}
              data-wait={o.value === want || o.value === question.asked?.value || undefined}
              disabled={disabled}
              onClick={() => choose(o.value)}
            >
              {labels[i]}
            </button>
          ))}
        </span>
      ) : (
        <select className="db-select" aria-label={point.name} disabled={disabled} value={String(question.asked?.value ?? want ?? (fits ? point.value : ''))} onChange={(event) => choose(event.target.value)}>
          {!fits && (
            <option value="" disabled>
              {t('dashboard.choose')}
            </option>
          )}
          {options.map((o, i) => (
            <option key={o.value} value={o.value}>
              {labels[i]}
            </option>
          ))}
        </select>
      )}
      {question.asked && !disabled && (
        <Question
          point={point}
          control={control}
          value={question.asked.value}
          ask={question}
          onYes={() => {
            void operation.send(question.asked!.value);
            question.drop();
          }}
        />
      )}
    </>
  );
}

/** A form opens in a dialog and stays there until the server took it, so nothing typed is lost. */
function Form({ point, control, operation, disabled }: ControlProps) {
  const { t } = useTranslation();
  const { target } = usePointTexts();
  const [open, setOpen] = useState(false);
  const pending = wanted(point, operation) !== undefined;
  const label = target(point, null);
  return (
    <>
      {point.value !== null && point.value !== undefined && !control.noFeedback && <Value point={point} />}
      <button type="button" className="db-button db-press" disabled={disabled} aria-disabled={pending || undefined} onClick={() => !pending && setOpen(true)}>
        {label}
      </button>
      {open && (
        <Dialog title={point.name} onClose={() => setOpen(false)} testId="form-dialog" input>
          <FormFields fields={control.fields ?? []} submit={label} disabled={disabled || pending} onSubmit={(values) => void operation.send(values).then((refusal) => refusal === null && setOpen(false))} />
          {operation.refusal && <p role="alert">{t(`dashboard.refused.${operation.refusal}`)}</p>}
          {disabled && <p role="status">{t('dashboard.notNow')}</p>}
        </Dialog>
      )}
    </>
  );
}

const CONTROLS = { switch: Switch, button: Trigger, slider: Slider, select: Select, form: Form };

/** The control of an operable point. */
export function Control({ point, operation, online, locked = false }: { point: PointState; operation: Operation; online: boolean; locked?: boolean }) {
  const control = point.definition.control!;
  const Kind = CONTROLS[control.kind];
  return (
    <div className="db-control" data-testid="tile-control">
      <Kind point={point} control={control} operation={operation} disabled={!online || locked || !point.listening} />
    </div>
  );
}
