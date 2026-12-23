import "./exposure.scss";

// Every page on a listener outside loopback says so: there is no login.
export function Exposure() {
  return (
    <div className="exposure" role="alert">
      <strong>No login.</strong> Anyone who can reach this network listener has developer access.
    </div>
  );
}
