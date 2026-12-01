import { forwardRef, useState, type InputHTMLAttributes } from "react";
import { Eye, EyeOff } from "lucide-react";
import { cn } from "@/lib/cn";
import { Input } from "@/ui/kit";

/** A password input with a show/hide button. Used by the sign-in and password forms. */
export const PasswordInput = forwardRef<HTMLInputElement, Omit<InputHTMLAttributes<HTMLInputElement>, "type">>(
  ({ className, disabled, ...props }, ref) => {
    const [shown, setShown] = useState(false);
    return (
      <span className="relative block">
        {/* The input stays first in the DOM so a wrapping <label> targets it, not the button. */}
        <Input ref={ref} type={shown ? "text" : "password"} disabled={disabled} className={cn("pr-11", className)} {...props} />
        <button
          type="button"
          onClick={() => setShown((v) => !v)}
          disabled={disabled}
          aria-label={shown ? "Hide password" : "Show password"}
          aria-pressed={shown}
          className="absolute right-0.5 top-0.5 flex h-9 w-9 items-center justify-center rounded-lg text-muted transition hover:text-fg disabled:pointer-events-none disabled:opacity-50"
        >
          {shown ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
        </button>
      </span>
    );
  },
);
PasswordInput.displayName = "PasswordInput";
