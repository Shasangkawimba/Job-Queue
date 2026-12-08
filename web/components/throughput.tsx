export interface Bin {
  done: number;
  dead: number;
}

const HEIGHT = 34;

/**
 * Strip batang per detik. Ini elemen utama layar: satu tatapan cukup untuk
 * tahu apakah kerja sedang mengalir.
 */
export default function Throughput({ bins }: { bins: Bin[] }) {
  const highest = Math.max(1, ...bins.map((b) => b.done + b.dead));
  const totalDone = bins.reduce((sum, b) => sum + b.done, 0);
  const totalDead = bins.reduce((sum, b) => sum + b.dead, 0);

  return (
    <section className="flow" aria-label="Throughput per detik">
      <div className="flow-head">
        <h2 className="flow-title">Yang selesai tiap detik</h2>
        <p className="flow-legend">
          <span className="flow-key" data-key="done" /> {totalDone} selesai
          {totalDead > 0 ? (
            <>
              <span className="flow-key" data-key="dead" /> {totalDead} gagal
            </>
          ) : null}
          <span className="flow-span">puncak {highest}/detik</span>
          <span className="flow-span">60 detik terakhir</span>
        </p>
      </div>

      <div className="flow-bars" style={{ height: HEIGHT }} role="img"
        aria-label={`${totalDone} job selesai dalam 60 detik terakhir`}>
        {bins.map((bin, i) => {
          const total = bin.done + bin.dead;
          const h = total === 0 ? 2 : Math.max(3, Math.round((total / highest) * HEIGHT));
          const doneH = total === 0 ? 0 : Math.round((bin.done / total) * h);
          const deadH = total === 0 ? 0 : h - doneH;
          return (
            <span
              key={i}
              className="flow-bar"
              data-empty={total === 0 ? "true" : "false"}
              style={{ height: `${h}px` }}
              title={`${bin.done} selesai, ${bin.dead} gagal`}
            >
              {deadH > 0 ? <span className="flow-seg" data-seg="dead" style={{ height: deadH }} /> : null}
              {doneH > 0 ? <span className="flow-seg" data-seg="done" style={{ height: doneH }} /> : null}
            </span>
          );
        })}
      </div>

      <div className="flow-axis">
        <span>60 detik lalu</span>
        {totalDone === 0 && totalDead === 0 ? (
          <span className="flow-note">belum ada job selesai sejak tab ini dibuka</span>
        ) : (
          <span />
        )}
        <span>sekarang</span>
      </div>
    </section>
  );
}
