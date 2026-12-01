import { create } from "zustand";
import type { ActiveJob, JobProgress, SpeedTest } from "@/lib/types";

// Background jobs (test-all, speed test) run on the gateway and report over
// one shared WebSocket channel. Their state lives here, outside any page, so
// leaving a page does not lose a running job and a second one cannot be
// started by accident.

export interface JobState {
  /** Running job id, or null when idle. */
  id: number | null;
  /** Started from this browser (as opposed to the gateway's own runs). */
  mine: boolean;
  pct: number;
  step: string;
  /** Wall-clock ms of the last frame, to detect a stalled job. */
  seen: number;
  /** Increments when a job this browser started finishes. */
  finished: number;
  /** Id of the most recently finished job (to ignore a late begin()). */
  lastDone: number | null;
  error: string | null;
}

interface SpeedState extends JobState {
  mode: "direct" | "tunnel" | null;
  result: SpeedTest | null;
}

interface JobsState {
  testAll: JobState;
  speed: SpeedState;
  begin: (kind: "test-all" | "speedtest", id: number, mode?: "direct" | "tunnel") => void;
  fail: (kind: "test-all" | "speedtest", error: string) => void;
  onFrame: (p: JobProgress) => void;
  adopt: (jobs: ActiveJob[]) => void;
  /** Drop jobs that stopped reporting (missed "done" frame). */
  sweep: (now: number) => void;
  reset: () => void;
}

const idle: JobState = { id: null, mine: false, pct: 0, step: "", seen: 0, finished: 0, lastDone: null, error: null };
const idleSpeed: SpeedState = { ...idle, mode: null, result: null };

/** A job with no frame for this long is treated as lost. */
export const JOB_STALL_MS = 90_000;

export const useJobs = create<JobsState>((set) => ({
  testAll: idle,
  speed: idleSpeed,

  begin: (kind, id, mode) =>
    set((s) => {
      // The "done" frame can arrive before the POST's response does (a very
      // short job). Count it as finished instead of waiting for a frame that
      // already came.
      if (kind === "test-all") {
        if (s.testAll.lastDone === id) return { testAll: { ...s.testAll, finished: s.testAll.finished + 1 } };
        return { testAll: { ...s.testAll, id, mine: true, pct: 0, step: "starting", seen: Date.now(), error: null } };
      }
      if (s.speed.lastDone === id) return { speed: { ...s.speed, mode: mode ?? null, finished: s.speed.finished + 1 } };
      return { speed: { ...s.speed, id, mine: true, pct: 0, step: "starting", seen: Date.now(), error: null, mode: mode ?? null, result: null } };
    }),

  fail: (kind, error) =>
    set((s) =>
      kind === "test-all"
        ? { testAll: { ...s.testAll, id: null, error } }
        : { speed: { ...s.speed, id: null, error } },
    ),

  onFrame: (p) =>
    set((s) => {
      const key = p.kind === "test-all" ? "testAll" : p.kind === "speedtest" ? "speed" : null;
      if (!key) return s;
      const cur = s[key];
      // Frames for a job other than the one we are tracking: adopt it only
      // when idle (a run the gateway or another tab started).
      if (cur.id !== null && cur.id !== p.job_id) return s;
      const mine = cur.id === p.job_id && cur.mine;
      if (p.done) {
        const next = {
          ...cur,
          id: null,
          mine: false,
          pct: 100,
          step: p.step,
          seen: Date.now(),
          error: p.error ?? null,
          lastDone: p.job_id,
          finished: mine ? cur.finished + 1 : cur.finished,
        };
        if (key === "speed") {
          return { speed: { ...(next as SpeedState), result: p.error ? null : ((p.result as SpeedTest) ?? null) } };
        }
        return { testAll: next };
      }
      return { [key]: { ...cur, id: p.job_id, mine, pct: p.pct, step: p.step, seen: Date.now() } } as Partial<JobsState>;
    }),

  adopt: (jobs) =>
    set((s) => {
      const out: Partial<JobsState> = {};
      for (const j of jobs) {
        if (j.kind === "test-all" && s.testAll.id === null) {
          out.testAll = { ...s.testAll, id: j.job_id, pct: j.pct, step: j.step, seen: Date.now() };
        } else if (j.kind === "speedtest" && s.speed.id === null) {
          out.speed = { ...s.speed, id: j.job_id, pct: j.pct, step: j.step, seen: Date.now(), mode: j.mode ?? s.speed.mode };
        }
      }
      return out;
    }),

  sweep: (now) =>
    set((s) => {
      const out: Partial<JobsState> = {};
      if (s.testAll.id !== null && now - s.testAll.seen > JOB_STALL_MS) {
        out.testAll = { ...s.testAll, id: null, error: s.testAll.mine ? "Lost contact with the test; results may be partial." : null };
      }
      if (s.speed.id !== null && now - s.speed.seen > JOB_STALL_MS) {
        out.speed = { ...s.speed, id: null, error: s.speed.mine ? "Lost contact with the speed test." : null };
      }
      return out;
    }),

  reset: () => set({ testAll: idle, speed: idleSpeed }),
}));
