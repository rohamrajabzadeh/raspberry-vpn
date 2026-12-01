import { useEffect, useState, type FormEvent } from "react";
import { Moon, ShieldCheck, Sun, TriangleAlert } from "lucide-react";
import { api, ApiError, explain, isNetworkError } from "@/lib/api";
import { useAuth } from "@/lib/auth";
import { useTheme } from "@/lib/theme";
import { cn } from "@/lib/cn";
import { Button, Field, Input, Notice, type Tone } from "@/ui/kit";
import { PasswordInput } from "@/components/LoginPasswordInput";

interface Problem {
  tone: Tone;
  text: string;
  /** Epoch ms until which sign-in is locked (429 with Retry-After). */
  until?: number;
}

export default function Login() {
  const { setUser } = useAuth();
  const { dark, setPref } = useTheme();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [missing, setMissing] = useState({ username: false, password: false });
  const [problem, setProblem] = useState<Problem | null>(null);
  const [wait, setWait] = useState(0);
  const [loading, setLoading] = useState(false);
  const [shake, setShake] = useState(false);

  // Count down from the deadline rather than decrementing, so a throttled
  // background tab does not fall behind.
  const until = problem?.until;
  useEffect(() => {
    if (!until) {
      setWait(0);
      return;
    }
    const tick = () => {
      const left = Math.ceil((until - Date.now()) / 1000);
      if (left <= 0) {
        setWait(0);
        setProblem(null);
      } else {
        setWait(left);
      }
    };
    tick();
    const t = window.setInterval(tick, 500);
    return () => window.clearInterval(t);
  }, [until]);

  // The problem is cleared when the countdown ends, so a deadline means locked.
  const locked = until !== undefined;

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (loading || locked) return;
    // Read the form itself: a browser autofill can fill the inputs without
    // firing the change events that update state.
    const form = new FormData(e.currentTarget);
    const u = String(form.get("username") ?? username).trim();
    const p = String(form.get("password") ?? password);
    setMissing({ username: !u, password: !p });
    if (!u || !p) return;

    setLoading(true);
    setProblem(null);
    try {
      const r = await api.login(u, p);
      setUser(r.username);
    } catch (err) {
      setProblem(describe(err));
      if (err instanceof ApiError && err.status === 401) setShake(true);
    } finally {
      setLoading(false);
    }
  };

  // `wait` is filled in by the effect; cover the first render after a 429.
  const left = wait || (until ? Math.max(1, Math.ceil((until - Date.now()) / 1000)) : 0);
  const message = until ? `Too many attempts. Try again in ${left} ${left === 1 ? "second" : "seconds"}.` : problem?.text;

  return (
    <div className="relative flex min-h-screen flex-col items-center justify-center bg-bg px-4 py-16">
      <Button
        variant="ghost"
        size="icon"
        className="absolute right-4 top-4"
        aria-label={dark ? "Switch to light theme" : "Switch to dark theme"}
        onClick={() => setPref(dark ? "light" : "dark")}
      >
        {dark ? <Sun className="h-[18px] w-[18px]" /> : <Moon className="h-[18px] w-[18px]" />}
      </Button>

      <form
        onSubmit={submit}
        noValidate
        onAnimationEnd={() => setShake(false)}
        className={cn(
          "w-full max-w-[24rem] rounded-3xl border border-border bg-surface p-6 shadow-pop sm:p-8",
          shake && "animate-shake",
        )}
      >
        <div className="mb-6 flex flex-col items-center text-center">
          <span className="mb-4 flex h-12 w-12 items-center justify-center rounded-full bg-accent/10 text-accent">
            <ShieldCheck className="h-6 w-6" />
          </span>
          <h1 className="text-xl font-semibold tracking-[-0.02em] text-fg">Resberry VPN</h1>
          <p className="mt-1 text-sm text-muted">Sign in to your gateway</p>
        </div>

        <div className="space-y-4">
          <Field label="Username" error={missing.username ? "Enter your username." : undefined}>
            <Input
              name="username"
              autoFocus
              required
              autoComplete="username"
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              value={username}
              onChange={(e) => {
                setUsername(e.target.value);
                setMissing((m) => ({ ...m, username: false }));
              }}
            />
          </Field>
          <Field label="Password" error={missing.password ? "Enter your password." : undefined}>
            <PasswordInput
              name="password"
              required
              autoComplete="current-password"
              value={password}
              onChange={(e) => {
                setPassword(e.target.value);
                setMissing((m) => ({ ...m, password: false }));
              }}
            />
          </Field>

          {problem && message && (
            <div role="alert">
              <Notice tone={problem.tone} icon={<TriangleAlert className="h-4 w-4" />}>
                <span className="tabular-nums">{message}</span>
              </Notice>
            </div>
          )}

          <Button type="submit" loading={loading} disabled={locked} className="w-full">
            Sign in
          </Button>
        </div>
      </form>

      <p className="mt-5 max-w-[24rem] text-center text-xs text-muted">Runs on your own device. No account, no cloud.</p>
    </div>
  );
}

function describe(e: unknown): Problem {
  if (isNetworkError(e)) {
    return { tone: "warn", text: "Can't reach the gateway. Check that this device is on the same network." };
  }
  if (e instanceof ApiError && e.status === 401) return { tone: "danger", text: "Wrong username or password." };
  if (e instanceof ApiError && e.status === 429) {
    return e.retryAfter && e.retryAfter > 0
      ? { tone: "warn", text: "", until: Date.now() + e.retryAfter * 1000 }
      : { tone: "warn", text: "Too many attempts. Try again in a few minutes." };
  }
  return { tone: "danger", text: explain(e) };
}
