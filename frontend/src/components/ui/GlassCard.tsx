import { twMerge } from "tailwind-merge";
import { motion, type HTMLMotionProps } from "framer-motion";
import type { ReactNode } from "react";

interface GlassCardProps extends HTMLMotionProps<"div"> {
  children: ReactNode;
  className?: string;
  hover?: boolean;
}

export const GlassCard = ({ children, className, hover = false, ...props }: GlassCardProps) => {
  return (
    <motion.div
      initial={false}
      className={twMerge(
        // Instrument: 6px radii and 16px padding instead of 16px/24px. Radii
        // come from --radius-ui so a card and the button inside it cannot drift.
        // Call sites that need a flush panel already pass their own p-*/rounded-*.
        "glass rounded-ui p-4 transition-colors duration-200",
        hover && "glass-hover hover:border-border-strong cursor-pointer",
        className
      )}
      {...props}
    >
      {children}
    </motion.div>
  );
};
