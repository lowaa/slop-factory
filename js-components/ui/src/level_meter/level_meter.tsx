import "./level_meter.scss";

export interface LevelMeterProps {
  label: string;
  // From 0 to 1.
  level: number;
}

const BARS = 12;

export default function LevelMeter({ label, level }: LevelMeterProps) {
  const percent = Math.round(Math.min(1, Math.max(0, level)) * 100);
  return (
    // oxlint-disable-next-line jsx-a11y/prefer-tag-over-role -- browsers draw <meter> as one bar of their own
    <div className="level-meter" role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent}>
      {Array.from({ length: BARS }, (_, i) => (
        // oxlint-disable-next-line react/no-array-index-key -- the bars are always the same ones
        <span key={i} data-lit={percent > (i * 100) / BARS} />
      ))}
    </div>
  );
}
