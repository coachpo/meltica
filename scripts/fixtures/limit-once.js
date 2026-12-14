module.exports = {
  metadata: {
    name: "limit-once", tag: "1.0.1", displayName: "Single sandbox limit",
    events: ["Trade", "ExecReport"],
    config: [
      { name: "size", type: "string", required: true },
      { name: "limit", type: "string", required: true }
    ]
  },
  create({ config, runtime, helpers }) {
    let order;
    return {
      onTrade() {
        if (order || !runtime.isSimulation?.()) return;
        order = runtime.placeOrder({
          side: "BUY", type: "LIMIT", tif: "GTC",
          quantity: config.size, price: config.limit
        });
      },
      onOrderFilled(_, event, report) {
        helpers.log(event.symbol, report.clientOrderId, report.avgFillPrice);
      }
    };
  }
};
