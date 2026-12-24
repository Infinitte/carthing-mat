package main

// GATT peripheral on the BlueZ D-Bus API (GattManager1 and
// LEAdvertisingManager1). See doc/org.bluez.GattManager.rst and
// doc/org.bluez.LEAdvertisingManager.rst in the BlueZ tree.

import (
	"fmt"
	"log"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	bluezBus  = "org.bluez"
	appPath   = dbus.ObjectPath("/carthingma")
	svcPath   = appPath + "/service0"
	advPath   = appPath + "/adv0"
	ifaceSvc  = "org.bluez.GattService1"
	ifaceChar = "org.bluez.GattCharacteristic1"
	ifaceAdv  = "org.bluez.LEAdvertisement1"
)

// Char is a characteristic exported on D-Bus.
type Char struct {
	path    dbus.ObjectPath
	uuid    string
	flags   []string
	props   *prop.Properties
	onWrite func([]byte)
	onRead  func() []byte // overrides the stored value when set
}

func (c *Char) ReadValue(_ map[string]dbus.Variant) ([]byte, *dbus.Error) {
	if c.onRead != nil {
		return c.onRead(), nil
	}
	v, err := c.props.Get(ifaceChar, "Value")
	if err != nil {
		return nil, err
	}
	return v.Value().([]byte), nil
}

func (c *Char) WriteValue(value []byte, _ map[string]dbus.Variant) *dbus.Error {
	if c.onWrite != nil {
		c.onWrite(append([]byte(nil), value...))
	}
	return nil
}

func (c *Char) StartNotify() *dbus.Error { return nil }
func (c *Char) StopNotify() *dbus.Error  { return nil }

// notify changes the value; BlueZ sends it as a notification to subscribers.
// It is lowercase so godbus does not export it as a D-Bus method.
func (c *Char) notify(value []byte) error {
	if err := c.props.Set(ifaceChar, "Value", dbus.MakeVariant(value)); err != nil {
		return err
	}
	return nil
}

type objectManager struct {
	objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
}

func (o *objectManager) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	return o.objects, nil
}

type advertisement struct{}

func (advertisement) Release() *dbus.Error {
	log.Print("BlueZ released the advertisement")
	return nil
}

// Peripheral holds the D-Bus connection and the service characteristics.
type Peripheral struct {
	conn    *dbus.Conn
	adapter dbus.BusObject
	Cmd     *Char
	State   *Char
	Auth    *Char
	Pair    *Char
}

// Handlers are the hub callbacks the peripheral calls.
type Handlers struct {
	OnState    func([]byte)
	OnAuth     func([]byte)
	OnPair     func([]byte)
	PairStatus func() []byte
}

func toVariants(m map[string]*prop.Prop) map[string]dbus.Variant {
	out := make(map[string]dbus.Variant, len(m))
	for k, p := range m {
		out[k] = dbus.MakeVariant(p.Value)
	}
	return out
}

// StartPeripheral registers the GATT service and the advertisement on the given adapter.
func StartPeripheral(adapterName, localName string, h Handlers) (*Peripheral, error) {
	conn, err := dbus.SystemBus()
	if err != nil {
		return nil, fmt.Errorf("system bus: %w", err)
	}
	adapterPath := dbus.ObjectPath("/org/bluez/" + adapterName)
	p := &Peripheral{conn: conn, adapter: conn.Object(bluezBus, adapterPath)}

	if err := p.adapter.Call("org.freedesktop.DBus.Properties.Set", 0,
		"org.bluez.Adapter1", "Powered", dbus.MakeVariant(true)).Err; err != nil {
		return nil, fmt.Errorf("power on %s: %w", adapterName, err)
	}

	p.Cmd = &Char{path: svcPath + "/char0", uuid: CmdUUID, flags: []string{"read", "notify"}}
	p.State = &Char{path: svcPath + "/char1", uuid: StateUUID, flags: []string{"write"}, onWrite: h.OnState}
	p.Auth = &Char{path: svcPath + "/char2", uuid: AuthUUID, flags: []string{"write", "notify"}, onWrite: h.OnAuth}
	p.Pair = &Char{path: svcPath + "/char3", uuid: PairUUID, flags: []string{"read", "write", "notify"},
		onWrite: h.OnPair, onRead: h.PairStatus}

	objects := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{}
	svcProps := map[string]*prop.Prop{
		"UUID":    {Value: ServiceUUID},
		"Primary": {Value: true},
	}
	if _, err := prop.Export(conn, svcPath, prop.Map{ifaceSvc: svcProps}); err != nil {
		return nil, err
	}
	objects[svcPath] = map[string]map[string]dbus.Variant{ifaceSvc: toVariants(svcProps)}

	for _, c := range []*Char{p.Cmd, p.State, p.Auth, p.Pair} {
		props := map[string]*prop.Prop{
			"UUID":    {Value: c.uuid},
			"Service": {Value: svcPath},
			"Flags":   {Value: c.flags},
			"Value":   {Value: []byte{}, Writable: true, Emit: prop.EmitTrue},
		}
		c.props, err = prop.Export(conn, c.path, prop.Map{ifaceChar: props})
		if err != nil {
			return nil, err
		}
		if err := conn.Export(c, c.path, ifaceChar); err != nil {
			return nil, err
		}
		objects[c.path] = map[string]map[string]dbus.Variant{ifaceChar: toVariants(props)}
	}
	if err := conn.Export(&objectManager{objects: objects}, appPath, "org.freedesktop.DBus.ObjectManager"); err != nil {
		return nil, err
	}

	if err := p.adapter.Call("org.bluez.GattManager1.RegisterApplication", 0,
		appPath, map[string]dbus.Variant{}).Err; err != nil {
		return nil, fmt.Errorf("RegisterApplication: %w", err)
	}

	// "peripheral" = connectable advertisement. HA only connects to connectable ones.
	advProps := map[string]*prop.Prop{
		"Type":         {Value: "peripheral"},
		"ServiceUUIDs": {Value: []string{ServiceUUID}},
		"LocalName":    {Value: localName},
		"Timeout":      {Value: uint16(0)},
	}
	if _, err := prop.Export(conn, advPath, prop.Map{ifaceAdv: advProps}); err != nil {
		return nil, err
	}
	if err := conn.Export(advertisement{}, advPath, ifaceAdv); err != nil {
		return nil, err
	}
	if err := p.adapter.Call("org.bluez.LEAdvertisingManager1.RegisterAdvertisement", 0,
		advPath, map[string]dbus.Variant{}).Err; err != nil {
		return nil, fmt.Errorf("RegisterAdvertisement: %w", err)
	}
	return p, nil
}

// Notify sends a notification on CMD, AUTH or PAIR.
func (p *Peripheral) Notify(uuid string, data []byte) error {
	switch uuid {
	case AuthUUID:
		return p.Auth.notify(data)
	case PairUUID:
		return p.Pair.notify(data)
	case CmdUUID:
		return p.Cmd.notify(data)
	}
	return fmt.Errorf("no characteristic %s", uuid)
}
